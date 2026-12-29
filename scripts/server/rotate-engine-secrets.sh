#!/usr/bin/env bash
# Rotates a deployed stack's engine secrets in the maintenance window
# (prod-readiness task 1.6, design D3; runbook docs/runbooks/rotate-secrets.md).
# Runs on the host as the stack's deploy user (deploy for staging,
# deploy-prod for production), from the stack directory the deploy bundle
# installs it in, next to deploy.sh and the scripts it reuses:
#
#   sudo -u deploy bash /opt/atsapbx/rotate-engine-secrets.sh --env staging [--dry-run]
#   sudo -u deploy-prod bash /opt/atsapbx-prod/rotate-engine-secrets.sh --env production [--dry-run]
#
# Rotated (secrets/<file>, 32 random bytes, URL-safe, as render-engine-conf.sh
# generates them):
#   ari_password        ARI user voipapp (ari.conf; the app's ARI_PASSWORD)
#   ami_password        AMI user voipapp (manager.conf; the app's AMI_PASSWORD)
#   engine_db_password  role asterisk_engine (res_pgsql.conf)
#   app_db_password     role atsapbx_app (DATABASE_URL)
#   worker_db_password  role atsap_outbox_worker (DATABASE_WORKER_URL)
# Not rotated: postgres_password (the superuser; compose interpolates it into
# the postgres service, so changing it recreates the database container).
#
# Steps: new values into secrets/.rotation (written whole, then renamed into
# place); ALTER ROLE through set-db-roles.sh; each secret file replaced by
# rename; render-engine-conf.sh and render-app-env.sh; Asterisk reloads
# res_pgsql, the manager and res_ari (restarted if a reload does not take);
# ARI, AMI and the three roles must accept the new values and refuse the old
# ones; the app is recreated; /readyz must answer. Ending the app's calls is
# why this runs in the window (LLD-01 §22).
#
# Idempotent: every step converges, and an interrupted run leaves
# secrets/.rotation behind, which the next run finishes with the same values
# instead of generating new ones. A completed run removes it. A run holds
# the stack lock deploy.sh takes, so a deploy never interleaves.
#
# On a stack running from OpenBao (/etc/atsapbx/<env>/openbao-migrated,
# task 2.5, design D3, D14.5) the current values come from the deploy's
# one-shot Agent (tmpfs), and only the three engine values are rotated:
# ari_password, ami_password, engine_db_password (the app's database roles
# move to OpenBao's database engine in task 2.6). The new values are written
# to atsapbx/engine/{ari,ami,asterisk_engine} as the AppRole `rotate`
# (bao-agent.sh rotate-put) before ALTER ROLE, so OpenBao always holds the
# value a deploy would set; the engine configuration is re-rendered onto the
# tmpfs <run>/engine-conf; the app's Agent is restarted so it renders the
# new ARI/AMI values (its .ready marker must change) before the app is
# recreated. The pending state is <run>/rotation (tmpfs): if a reboot loses
# it half-way, a deploy sets every role from OpenBao again.
#
# Never prints a secret, and never puts one on a command line: values travel
# through 0600 files and stdin only (CI logs are public). --dry-run checks
# the preconditions and prints the plan; it changes nothing.
set -euo pipefail
STACK_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$STACK_DIR"

die() { echo "rotate-engine-secrets: $*" >&2; exit 1; }
USAGE="usage: rotate-engine-secrets.sh --env staging|production [--dry-run]"

ENV_ARG="" DRY_RUN=0
while [ $# -gt 0 ]; do
  case "$1" in
    --env) ENV_ARG="${2:-}"; shift 2 || die "$USAGE" ;;
    --dry-run) DRY_RUN=1; shift ;;
    *) die "$USAGE" ;;
  esac
done
case "$ENV_ARG" in staging | production) ;; *) die "$USAGE" ;; esac

# --- Preconditions (dry run included) -----------------------------------

[ "$(id -u)" -ne 0 ] || die "run as the stack's deploy user, not root (sudo -u <deploy user> bash $0 ...)"
# host.env is root's, outside the stack directory (bootstrap.sh, task 1.7);
# a stack bootstrapped before that still has it here. ATSAPBX_ETC_DIR is
# for the K tests.
HOST_ENV="${ATSAPBX_ETC_DIR:-/etc/atsapbx}/${ENV_ARG}/host.env"
if [ ! -f "$HOST_ENV" ] && [ -f host.env ]; then
  HOST_ENV="$STACK_DIR/host.env"
  echo "WARNING: host.env is still in the stack directory: re-run scripts/server/bootstrap.sh --env ${ENV_ARG} as root"
fi
[ -f "$HOST_ENV" ] || die "host.env missing (${HOST_ENV}): not a bootstrapped stack"
hostenv() { awk -v k="$1" 'index($0, k "=") == 1 { v = substr($0, length(k) + 2) } END { print v }' "$HOST_ENV"; }
ENV_NAME="$(hostenv ATSAPBX_ENV)"
[ "$ENV_NAME" = "$ENV_ARG" ] || die "refused: --env ${ENV_ARG} but ${STACK_DIR} is ${ENV_NAME:-unset}"
[ "$(hostenv STACK_DIR)" = "$STACK_DIR" ] || die "refused: --env ${ENV_ARG} but ${HOST_ENV} STACK_DIR is not ${STACK_DIR}"
PROJECT="$(hostenv COMPOSE_PROJECT_NAME)"
SITE="$(hostenv SITE_ADDRESS)"
[ -n "$PROJECT" ] && [ -n "$SITE" ] || die "host.env lacks COMPOSE_PROJECT_NAME or SITE_ADDRESS"
for f in .env docker-compose.server.yml render-engine-conf.sh render-app-env.sh set-db-roles.sh; do
  [ -f "$f" ] || die "$f missing in ${STACK_DIR}: deploy the stack first"
done
[ -d conf.prod ] || die "conf.prod missing in ${STACK_DIR}: deploy the stack first"
# OpenBao on or off for this stack (D-110, task 2.10), as deploy.sh.
BAO_MODE="$(hostenv OPENBAO)"
case "${BAO_MODE:=on}" in
  on) [ -f docker-compose.openbao.yml ] || die "docker-compose.openbao.yml missing in ${STACK_DIR}: deploy the stack first" ;;
  off) ;;
  *) die "host.env: OPENBAO must be on or off" ;;
esac
OPENBAO=0
if [ -f "${ATSAPBX_ETC_DIR:-/etc/atsapbx}/${ENV_ARG}/openbao-migrated" ]; then
  [ "$BAO_MODE" = on ] || die "refused: host.env says OPENBAO=off but the stack runs from OpenBao"
  OPENBAO=1
  RUN_DIR="${ATSAPBX_RUN_DIR:-/run/atsapbx/${ENV_ARG}}"
  [ -d "$RUN_DIR" ] && [ -O "$RUN_DIR" ] || die "${RUN_DIR} missing or not owned by $(id -un): run as the stack's deploy user"
  for f in bao-agent.sh docker-compose.openbao-agent.yml; do
    [ -f "$f" ] || die "$f missing in ${STACK_DIR}: deploy the stack first"
  done
  export OPENBAO_RUN_DIR="$RUN_DIR" ENGINE_CONF_DIR="$RUN_DIR/engine-conf"
else
  [ -d secrets ] && [ -O secrets ] || die "secrets/ missing or not owned by $(id -un): run as the stack's deploy user"
fi

exec 9> .stack.lock
flock -n 9 || die "another rotation or a deploy holds ${STACK_DIR}/.stack.lock; try again when it ends"

if [ "$OPENBAO" -eq 1 ]; then
  ROTATED=(ari_password ami_password engine_db_password)
  DB_ROLES=("asterisk_engine engine_db_password atsapbx")
  PENDING="$RUN_DIR/rotation"
  # The current values (the deploy's Agent, tmpfs), shredded on exit; the
  # merged set (current + new) is what the steps below read as secrets/.
  trap 'bash ./bao-agent.sh shred-deploy --env "$ENV_NAME"' EXIT
  CUR="$(bash ./bao-agent.sh render-deploy --env "$ENV_NAME" | tail -n 1)"
  [ -d "$CUR" ] || die "the deploy's Agent rendered nothing"
  SEC="$CUR"
else
  ROTATED=(ari_password ami_password engine_db_password app_db_password worker_db_password)
  # role secret-file database, for the old/new login checks.
  DB_ROLES=(
    "asterisk_engine engine_db_password atsapbx"
    "atsapbx_app app_db_password atsapbx"
    "atsap_outbox_worker worker_db_password atsapbx"
  )
  PENDING="secrets/.rotation"
  SEC=secrets
fi

valid_secret() {
  local v
  [ -f "$1" ] && v="$(cat "$1")" && [ "${#v}" -ge 32 ] && [[ "$v" =~ ^[A-Za-z0-9_-]+$ ]] && [[ "$v" != *devpassword* ]]
}
# wipe <dir>: overwrites the files that held values, then removes the dir.
wipe() {
  [ -e "$1" ] || return 0
  find "$1" -type f -exec shred -u {} + 2>/dev/null || true
  rm -rf "$1"
}
for f in "${ROTATED[@]}" postgres_password; do
  valid_secret "$SEC/$f" || die "secret $f is missing or malformed in ${SEC}/ (a deploy creates it)"
done

# One running container of a compose service of this stack.
container_of() {
  docker ps -q --filter "label=com.docker.compose.project=${PROJECT}" \
    --filter "label=com.docker.compose.service=$1" | head -n 1
}
PG_CID="$(container_of postgres)"
AST_CID="$(container_of asterisk)"
APP_CID="$(container_of app)"
[ -n "$PG_CID" ] && [ -n "$AST_CID" ] && [ -n "$APP_CID" ] \
  || die "the ${PROJECT} stack is not running (postgres, asterisk and app must be up)"
# The app is recreated on the image it runs now (the compose file needs the tag).
IMAGE_TAG="$(docker inspect --format '{{.Config.Image}}' "$APP_CID")"
IMAGE_TAG="${IMAGE_TAG##*:}"
[[ "$IMAGE_TAG" =~ ^[0-9a-f]{40}$ ]] || die "cannot tell the running image tag of the app"
export IMAGE_TAG
PGUSER_NAME="$(awk 'index($0, "POSTGRES_USER=") == 1 { v = substr($0, 15) } END { print v }' .env)"
[ -n "$PGUSER_NAME" ] || die "POSTGRES_USER is not set in .env"
COMPOSE=(docker compose -p "$PROJECT" -f docker-compose.server.yml --env-file .env --env-file "$HOST_ENV")
[ "$BAO_MODE" = off ] || COMPOSE+=(-f docker-compose.openbao.yml)
[ "$OPENBAO" -eq 0 ] || COMPOSE+=(-f docker-compose.openbao-agent.yml)

echo "== ${ENV_NAME}: rotating engine secrets of ${PROJECT} (image ${IMAGE_TAG})"
if [ -d "$PENDING" ]; then
  echo "an interrupted rotation is pending: this run finishes it with its values"
fi
if [ "$DRY_RUN" -eq 1 ]; then
  cat <<EOF
dry run: nothing changed. A run would:
  1. ${PENDING}: $([ -d "$PENDING" ] && echo "reuse the pending values" || echo "generate new values") for ${ROTATED[*]}$([ "$OPENBAO" -eq 0 ] || printf '\n     and write them to OpenBao atsapbx/engine/* (AppRole rotate)')
  2. ALTER ROLE $(for e in "${DB_ROLES[@]}"; do printf '%s ' "${e%% *}"; done)(set-db-roles.sh, superuser ${PGUSER_NAME} unchanged)
  3. $([ "$OPENBAO" -eq 0 ] && echo "replace those secret files; re-render engine-conf/ and .env (0600)" || echo "re-render the tmpfs engine-conf; restart the app's Agent until it renders them")
  4. Asterisk: module reload res_pgsql.so, manager reload, module reload res_ari.so
  5. check ARI, AMI and the roles accept the new values and refuse the old ones
  6. recreate the app (ends its calls) and wait for https://${SITE}/readyz
EOF
  exit 0
fi

# --- Rotation ------------------------------------------------------------

umask 077
gen_secret() { openssl rand -base64 32 | tr '+/' '-_' | tr -d '=\n' > "$1"; }

# 1. New values (and the old ones, for the refusal checks), written whole
#    in a scratch directory and renamed into place, so a pending rotation is
#    always complete.
if [ ! -d "$PENDING" ]; then
  wipe "$PENDING.tmp"
  mkdir -m 0700 "$PENDING.tmp" "$PENDING.tmp/new" "$PENDING.tmp/old"
  for f in "${ROTATED[@]}"; do
    cp "$SEC/$f" "$PENDING.tmp/old/$f"
    gen_secret "$PENDING.tmp/new/$f"
    valid_secret "$PENDING.tmp/new/$f" || die "generated a malformed value for $f"
  done
  mv "$PENDING.tmp" "$PENDING"
  echo "new values generated for: ${ROTATED[*]}"
fi
# new_file <name>: the new value's file (still pending, or already in place).
new_file() { if [ -f "$PENDING/new/$1" ]; then echo "$PENDING/new/$1"; else echo "$SEC/$1"; fi; }

if [ "$OPENBAO" -eq 1 ]; then
  # 1b. OpenBao first: from here a deploy (which sets every role from KV)
  #     converges on the new values even if this run stops.
  echo "== OpenBao"
  # The app's Agent re-reads KV on its own every few minutes, so take the
  # .ready marker (KV versions only) now, before the put: step 6b waits for
  # it to differ from this, whenever the Agent picks the new versions up.
  AGENT_CID="$(container_of openbao-agent)"
  ready_marker() { [ -n "$AGENT_CID" ] || return 0; docker cp "$AGENT_CID:/run/atsapbx/secrets/.ready" - 2>/dev/null | tar -xO 2>/dev/null || true; }
  ready_before="$(ready_marker)"
  bash ./bao-agent.sh rotate-put --env "$ENV_NAME" --from "$PENDING/new"
  # The merged set the later steps read: current values, new ones over them.
  wipe "$PENDING/merged"
  mkdir -m 0700 "$PENDING/merged"
  cp "$CUR"/* "$PENDING/merged/"
  cp "$PENDING"/new/* "$PENDING/merged/"
  SEC="$PENDING/merged"
fi

# 2. ALTER ROLE through the deploy's privileged stage, on a secrets set
#    holding the new role values and the superuser's current one.
echo "== database roles"
wipe "$PENDING/db"
mkdir -m 0700 "$PENDING/db"
for f in engine_db_password app_db_password worker_db_password; do cp "$(new_file "$f")" "$PENDING/db/$f"; done
cp "$SEC/postgres_password" "$PENDING/db/postgres_password"
DB_ROLE_ARGS=()
if [ "$OPENBAO" -eq 1 ] && [ "$(cat "$SEC/db_source")" = static ]; then DB_ROLE_ARGS+=(--static-roles); fi
bash ./set-db-roles.sh --container "$PG_CID" --secrets "$PENDING/db" --superuser "$PGUSER_NAME" "${DB_ROLE_ARGS[@]}"
wipe "$PENDING/db"

if [ "$OPENBAO" -eq 1 ]; then
  # 3-4. No file to replace: OpenBao holds the values. Engine configuration
  #      onto the tmpfs (in place: single-file bind mounts).
  echo "== engine configuration (tmpfs)"
  bash ./render-engine-conf.sh --templates ./conf.prod --secrets "$SEC" --no-generate --out "$ENGINE_CONF_DIR" \
    --env-file .env --env-file "$HOST_ENV"
else
  # 3. Each secret file replaced by a rename (same directory, so atomic).
  for f in "${ROTATED[@]}"; do
    if [ -f "$PENDING/new/$f" ]; then
      chmod 0600 "$PENDING/new/$f"
      mv -f "$PENDING/new/$f" "secrets/$f"
    fi
  done
  echo "secret files replaced"

  # 4. Engine configuration (in place: single-file bind mounts) and the app's .env.
  echo "== engine configuration and app credentials"
  bash ./render-engine-conf.sh --templates ./conf.prod --secrets ./secrets --out ./engine-conf \
    --env-file .env --env-file "$HOST_ENV"
  bash ./render-app-env.sh --secrets ./secrets --env-file .env
fi

# 5. Asterisk picks the new values up.
cli() { docker exec "$AST_CID" asterisk -rx "$1" >/dev/null 2>&1; }
reload_engine() {
  local ok=0
  cli 'module reload res_pgsql.so' || ok=1
  cli 'manager reload' || ok=1
  cli 'module reload res_ari.so' || ok=1
  return "$ok"
}

# probe ari|ami <secret file>: logs in to ARI or AMI as voipapp with the
# file's value, from the postgres container (on the stack network, which
# manager.conf permits; ARI and AMI are not published). The credential goes
# in on stdin and stays in shell builtins. Succeeds if the login is accepted.
probe() {
  local out
  case "$1" in
    ari)
      out="$( { printf 'voipapp:%s' "$(cat "$2")" | base64 | tr -d '\n'; echo; } | docker exec -i "$PG_CID" sh -c '
        IFS= read -r cred
        printf "GET /ari/asterisk/info HTTP/1.0\r\nHost: asterisk\r\nAuthorization: Basic %s\r\n\r\n" "$cred" \
          | nc -w 5 asterisk 8088 | head -n 1' 2>/dev/null || true)"
      [[ "$out" =~ ^HTTP/1\.[01]\ 200 ]]
      ;;
    ami)
      out="$( { cat "$2"; echo; } | docker exec -i "$PG_CID" sh -c '
        IFS= read -r secret
        printf "Action: Login\r\nUsername: voipapp\r\nSecret: %s\r\nEvents: off\r\n\r\nAction: Logoff\r\n\r\n" "$secret" \
          | nc -w 5 asterisk 5038' 2>/dev/null || true)"
      grep -q 'Authentication accepted' <<<"$out"
      ;;
  esac
}
engine_takes_new() {
  local _
  for _ in $(seq 1 10); do
    probe ari "$SEC/ari_password" && probe ami "$SEC/ami_password" && return 0
    sleep 2
  done
  return 1
}

echo "== engine reload"
reload_engine || echo "a reload command failed; checking the logins"
if ! engine_takes_new; then
  echo "the engine did not take the new ARI/AMI values on reload: restarting it (ends its calls)"
  docker restart "$AST_CID" >/dev/null
  for _ in $(seq 1 60); do cli 'core waitfullybooted' && break; sleep 2; done
  engine_takes_new || die "ARI or AMI refuses the new value after an engine restart (the old ones stay in ${PENDING}/old; re-run to retry)"
fi
echo "ARI and AMI accept the new values"

# 6. The old values must be dead everywhere.
# db_login <role> <database> <secret file>: a password login over the
# postgres container's network address, as set-db-roles.sh checks.
db_login() {
  { cat "$3"; echo; } | docker exec -i -e PGCONNECT_TIMEOUT=5 "$PG_CID" sh -c '
    IFS= read -r PGPASSWORD; export PGPASSWORD
    addr="$(hostname -i | tr " " "\n" | grep -v "^127\." | head -n 1)"
    [ -n "$addr" ] || exit 3
    exec psql -X -w -At -h "$addr" -U "$1" -d "$2" -c "select 1"' sh "$1" "$2" >/dev/null 2>&1
}
for f in ari_password ami_password; do
  [ -f "$PENDING/old/$f" ] || continue
  ! probe "${f%_password}" "$PENDING/old/$f" || die "${f%_password} still accepts the old value"
done
for entry in "${DB_ROLES[@]}"; do
  read -r role file db <<<"$entry"
  db_login "$role" "$db" "$SEC/$file" || die "role ${role} refuses its new value"
  [ -f "$PENDING/old/$file" ] || continue
  ! db_login "$role" "$db" "$PENDING/old/$file" || die "role ${role} still accepts the old value"
done
echo "old values refused: ARI, AMI, $(for e in "${DB_ROLES[@]}"; do printf '%s ' "${e%% *}"; done)"

if [ "$OPENBAO" -eq 1 ]; then
  # 6b. The app's Agent renders the new ARI/AMI values: restart it and wait
  #     for its .ready marker (KV versions only) to change.
  echo "== the app's Agent"
  [ -n "$AGENT_CID" ] || die "the app's Agent is not running (OpenBao values are written; a deploy finishes this)"
  docker restart "$AGENT_CID" >/dev/null
  rendered=0
  for _ in $(seq 1 60); do
    now="$(ready_marker)"
    if [ -n "$now" ] && [ "$now" != "$ready_before" ]; then rendered=1; break; fi
    sleep 2
  done
  [ "$rendered" -eq 1 ] || die "the app's Agent did not render the new values within 2 minutes (OpenBao holds them; re-run or deploy)"
  echo "the app's Agent rendered the new values"
fi

# 7. The app on its new credentials.
echo "== app restart"
"${COMPOSE[@]}" up -d --no-deps --pull never --force-recreate --wait --wait-timeout 300 app
ready=0
for _ in $(seq 1 30); do
  if curl -fsS -o /dev/null "https://${SITE}/readyz"; then ready=1; break; fi
  sleep 5
done
[ "$ready" -eq 1 ] || die "https://${SITE}/readyz is not ready after the restart (secrets are rotated; see the runbook)"

# 8. Done: the pending state (and the old values with it) goes.
wipe "$PENDING"
echo "rotated ${#ROTATED[@]} secrets on ${ENV_NAME}: ${ROTATED[*]}; app ready"
