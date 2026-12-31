#!/usr/bin/env bash
# Deploys one AtsaPBX stack on the shared host (D-108, D-109; prod-readiness
# design D1, D3). Runs as the stack's deploy user from its stack directory
# (/opt/atsapbx for staging, /opt/atsapbx-prod for production), through the
# forced command bootstrap.sh installs, after the workflow has unpacked the
# bundle there (compose file, this script, render-engine-conf.sh,
# render-app-env.sh, set-db-roles.sh, rotate-engine-secrets.sh, conf.prod/,
# postgres/init, env.example) and logged Docker in to GHCR.
#
#   deploy.sh [--env staging|production] <40-hex image tag>
#
# The environment comes from --env (the current gate passes it) or, for the
# D-108 gate that passes only the tag, from the host.env whose STACK_DIR is
# this directory; both must agree. host.env is /etc/atsapbx/<env>/host.env
# (root's, task 1.7); a stack directory's own host.env is read only while
# that file does not exist yet, with a warning.
set -euo pipefail
STACK_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$STACK_DIR"

ENV_ARG=""
if [ "${1:-}" = "--env" ]; then ENV_ARG="${2:?usage: deploy.sh [--env staging|production] <image-tag>}"; shift 2; fi
TAG="${1:?usage: deploy.sh [--env staging|production] <image-tag>}"
[[ "$TAG" =~ ^[0-9a-f]{40}$ ]] || { echo "image tag must be a 40-hex commit" >&2; exit 2; }

# host.env is root's (bootstrap.sh writes /etc/atsapbx/<env>/host.env,
# 0644), outside this deploy-owned directory, so the deploy user cannot
# replace the settings it deploys with. ATSAPBX_ETC_DIR is for the K tests.
ETC_DIR="${ATSAPBX_ETC_DIR:-/etc/atsapbx}"
hostenv_of() { awk -v k="$2" 'index($0, k "=") == 1 { v = substr($0, length(k) + 2) } END { print v }' "$1"; }
HOST_ENV=""
if [ -n "$ENV_ARG" ]; then
  [ ! -f "$ETC_DIR/$ENV_ARG/host.env" ] || HOST_ENV="$ETC_DIR/$ENV_ARG/host.env"
else
  for f in "$ETC_DIR"/*/host.env; do
    if [ -f "$f" ] && [ "$(hostenv_of "$f" STACK_DIR)" = "$STACK_DIR" ]; then HOST_ENV="$f"; break; fi
  done
fi
if [ -z "$HOST_ENV" ] && [ -f host.env ]; then
  # A stack bootstrapped before task 1.7: still deployable, until the
  # bootstrap is re-run (it moves the file and removes this one).
  HOST_ENV="$STACK_DIR/host.env"
  echo "WARNING: host.env is still in the stack directory, where the deploy user can replace it:" \
    "re-run scripts/server/bootstrap.sh --env ${ENV_ARG:-<env>} on the host to move it to ${ETC_DIR}/<env>/host.env"
fi
[ -n "$HOST_ENV" ] || {
  echo "host.env missing in ${ETC_DIR}/${ENV_ARG:-<env>}/: run scripts/server/bootstrap.sh --env <env> on the host first" >&2
  exit 1
}
hostenv() { hostenv_of "$HOST_ENV" "$1"; }
ENV_NAME="$(hostenv ATSAPBX_ENV)"
case "$ENV_NAME" in staging | production) ;; *) echo "host.env: ATSAPBX_ENV must be staging or production" >&2; exit 1 ;; esac
[ -z "$ENV_ARG" ] || [ "$ENV_ARG" = "$ENV_NAME" ] || {
  echo "refused: --env ${ENV_ARG} but ${HOST_ENV} is ${ENV_NAME}" >&2; exit 1
}
[ "$(hostenv STACK_DIR)" = "$STACK_DIR" ] || { echo "refused: ${HOST_ENV} STACK_DIR is not ${STACK_DIR}" >&2; exit 1; }
SITE="$(hostenv SITE_ADDRESS)"
PROJECT="$(hostenv COMPOSE_PROJECT_NAME)"
COMPOSE=(docker compose -p "$PROJECT" -f docker-compose.server.yml --env-file .env --env-file "$HOST_ENV")

# OpenBao on or off for this stack (D-110, task 2.10). Off is a
# self-hosted install's choice (bootstrap.sh OPENBAO=off): no OpenBao
# container, secrets stay in root-only files. A host.env without the line
# predates the choice and is on.
BAO_MODE="$(hostenv OPENBAO)"
case "${BAO_MODE:=on}" in
  on)
    [ -f docker-compose.openbao.yml ] || { echo "refused: the bundle has no docker-compose.openbao.yml" >&2; exit 1; }
    COMPOSE+=(-f docker-compose.openbao.yml) ;;
  off) ;;
  *) echo "host.env: OPENBAO must be on or off" >&2; exit 1 ;;
esac

# Where the stack's secrets come from (task 2.4, design D14.5). Once
# bao-migrate-secrets.sh has copied them into OpenBao it writes this
# root-owned marker: from then on the deploy's one-shot Agent renders the
# engine and database values onto tmpfs (<run>/deploy/secrets), the
# engine configuration goes to the tmpfs <run>/engine-conf (task 2.5), the
# app's Agent renders the app's values for it, and the plain files are
# shredded once /readyz is ready. Before it, slice 1's files are used.
MIGRATED="${ETC_DIR}/${ENV_NAME}/openbao-migrated"
OPENBAO=0
if [ -f "$MIGRATED" ] && [ "$BAO_MODE" = off ]; then
  echo "refused: ${HOST_ENV} says OPENBAO=off but the stack runs from OpenBao (${MIGRATED}):" \
    "turning it off would leave the stack without its secrets" >&2
  exit 1
elif [ -f "$MIGRATED" ]; then
  OPENBAO=1
  RUN_DIR="${ATSAPBX_RUN_DIR:-/run/atsapbx/${ENV_NAME}}"
  [ -d "$RUN_DIR" ] && [ -w "$RUN_DIR" ] || {
    echo "refused: ${RUN_DIR} is missing or not writable: re-run scripts/server/bootstrap.sh --env ${ENV_NAME} on the host" >&2
    exit 1
  }
  for f in bao-agent.sh docker-compose.openbao-agent.yml openbao/agent/app.hcl openbao/agent/deploy.hcl; do
    [ -f "$f" ] || { echo "refused: the bundle has no ${f}" >&2; exit 1; }
  done
  APP_AGENT_SHA="$(sha256sum openbao/agent/app.hcl | awk '{print $1}')"
  export APP_AGENT_SHA
  export OPENBAO_RUN_DIR="$RUN_DIR" ENGINE_CONF_DIR="$RUN_DIR/engine-conf"
  # The superuser's password stays out of the postgres container's
  # environment (the shell wins over --env-file): the image reads it only
  # to initialise an empty data directory, and audit.sh enforces it.
  export POSTGRES_PASSWORD=""
  COMPOSE+=(-f docker-compose.openbao-agent.yml)
elif [ -f .env ] && [ ! -d secrets ] && ! grep -q '^ARI_PASSWORD=.' .env; then
  # The plain secrets are gone (shredded after a migration) but the marker
  # is not there: rendering now would generate new, wrong values.
  echo "refused: ${STACK_DIR}/secrets and .env's secrets are gone but ${MIGRATED} is missing:" \
    "restore the marker (the stack runs from OpenBao) before deploying" >&2
  exit 1
fi
echo "== ${ENV_NAME}: ${PROJECT} at ${SITE}, image ${TAG}$([ "$OPENBAO" -eq 0 ] || echo ", secrets from OpenBao")"

# One deploy or secret rotation at a time (rotate-engine-secrets.sh takes
# the same lock): a deploy between a rotation's ALTER ROLE and its re-render
# would undo half of it. Wait for a rotation in the window to end.
exec 9> .stack.lock
flock -w 900 9 || { echo "refused: ${STACK_DIR}/.stack.lock still held after 15 minutes (a secret rotation?)" >&2; exit 1; }
if [ -d secrets/.rotation ]; then
  echo "WARNING: an interrupted secret rotation is pending; this deploy runs on the current secrets." \
    "Finish it with rotate-engine-secrets.sh --env ${ENV_NAME} (docs/runbooks/rotate-secrets.md)."
fi

# Asterisk's log directory is a host path the bootstrap creates (task 1.5):
# without it Docker would create it root-owned and the engine could not
# write its security log. Refuse before anything restarts.
LOG_DIR="$(hostenv ASTERISK_LOG_DIR)"
if [ -z "$LOG_DIR" ] || [ ! -d "$LOG_DIR" ] || [ ! -w "$LOG_DIR" ]; then
  echo "refused: ASTERISK_LOG_DIR (${LOG_DIR:-unset in host.env}) is not a directory this user can write:" \
    "re-run scripts/server/bootstrap.sh --env ${ENV_NAME} on the host" >&2
  exit 1
fi

# OpenBao's host side (task 2.2): the TLS material and the audit directory
# the bootstrap creates, and the pinned secrets subnet. Without them Docker
# would create root-owned empty directories and the server could not start.
# With OpenBao off only the subnet is needed (postgres's second network).
BAO_HOST_KEYS="SECRETS_SUBNET OPENBAO_TLS_DIR OPENBAO_AUDIT_DIR"
[ "$BAO_MODE" = on ] || BAO_HOST_KEYS="SECRETS_SUBNET"
for k in $BAO_HOST_KEYS; do
  v="$(hostenv "$k")"
  if [ -z "$v" ] || { [ "$k" != SECRETS_SUBNET ] && [ ! -d "$v" ]; }; then
    echo "refused: ${k} (${v:-unset in host.env}) is missing:" \
      "re-run scripts/server/bootstrap.sh --env ${ENV_NAME} on the host" >&2
    exit 1
  fi
done
[ "$BAO_MODE" = off ] || [ -f openbao/openbao.hcl ] || { echo "refused: the bundle has no openbao/openbao.hcl" >&2; exit 1; }

# First deploy only: an .env from the example, with random JWT and media
# signing keys. Its development credentials are replaced below (render-app-env.sh).
if [ ! -f .env ]; then
  umask 077
  cp env.example .env
  sed -i "s/^ATSAPBX_JWT_KEY=.*/ATSAPBX_JWT_KEY=$(openssl rand -hex 32)/" .env
  sed -i "s/^ATSAPBX_MEDIA_SIGNING_KEY=.*/ATSAPBX_MEDIA_SIGNING_KEY=$(openssl rand -hex 32)/" .env
  sed -i '/^NATS_URL=/d;/^ARI_URL=/d;/^AMI_ADDR=/d' .env
  echo "first deploy: created .env"
  umask 022
fi

export IMAGE_TAG="$TAG"
if [ "$OPENBAO" -eq 1 ]; then
  echo "== OpenBao: the deploy's values (one-shot Agent, tmpfs)"
  # The server keeps running across deploys; it must be up and unsealed
  # (staging's unsealer does that after a start; production: the owner).
  "${COMPOSE[@]}" up -d --wait --wait-timeout 120 openbao
  for _ in $(seq 1 30); do
    [ "$("${COMPOSE[@]}" exec -T openbao bao status -format=json 2>/dev/null | jq -r '.sealed')" = false ] && break
    sleep 2
  done
  # Shredded on exit, success or failure: they are only needed below.
  trap 'bash ./bao-agent.sh shred-deploy --env "$ENV_NAME"' EXIT
  SECRETS_DIR="$(bash ./bao-agent.sh render-deploy --env "$ENV_NAME" | tail -n 1)"
  [ -d "$SECRETS_DIR" ] || { echo "refused: the deploy's Agent rendered nothing" >&2; exit 1; }

  echo "== engine configuration (tmpfs)"
  install -d -m 0750 "$ENGINE_CONF_DIR"
  bash ./render-engine-conf.sh --templates ./conf.prod --secrets "$SECRETS_DIR" --no-generate \
    --out "$ENGINE_CONF_DIR" --env-file .env --env-file "$HOST_ENV"

  echo "== app credentials (the app's Agent)"
  # A fresh secret_id for the app's Agent; app.env without any secret.
  bash ./bao-agent.sh app-secret-id --env "$ENV_NAME"
  bash ./render-app-env.sh --openbao --env-file .env

  # Preflight: recreate the Agent if openbao/agent/app.hcl changed (via
  # APP_AGENT_SHA label; a bind-mount edit alone does not recreate it) and
  # confirm .ready lists every KV entry in app.hcl before pull, set-db-roles,
  # or replacing the running app. A missing entry fails here while the old
  # app keeps serving.
  "${COMPOSE[@]}" up -d --no-deps --wait --wait-timeout 120 openbao-agent
  AGENT_CID="$("${COMPOSE[@]}" ps -q openbao-agent 2>/dev/null || true)"
  [ -n "$AGENT_CID" ] || { echo "refused: openbao-agent container not found" >&2; exit 1; }
  EXPECTED_READY_KEYS="$(awk -F'# ' '/# (app|engine)\/[a-z0-9_]+ / { split($2, a, " "); print "# " a[1] " " }' openbao/agent/app.hcl)"
  [ -n "$EXPECTED_READY_KEYS" ] || { echo "refused: no expected entries parsed from openbao/agent/app.hcl" >&2; exit 1; }
  ready_ok=0
  for _ in $(seq 1 60); do
    ready_body="$(docker cp "$AGENT_CID:/run/atsapbx/secrets/.ready" - 2>/dev/null | tar -xO 2>/dev/null || true)"
    if [ -n "$ready_body" ]; then
      ready_ok=1
      while IFS= read -r want; do
        [ -z "$want" ] || grep -qF -- "$want" <<<"$ready_body" || ready_ok=0
      done <<<"$EXPECTED_READY_KEYS"
      [ "$ready_ok" -eq 1 ] && break
    fi
    sleep 2
  done
  if [ "$ready_ok" -ne 1 ]; then
    echo "refused: openbao-agent did not render every entry in openbao/agent/app.hcl (run bao-migrate-secrets.sh --env ${ENV_NAME} --add-missing if a new secret was added)" >&2
    exit 1
  fi
else
  echo "== engine configuration"
  # Generates missing secrets (0600) and renders conf.prod; refuses, before
  # anything restarts, on a development default or an unrendered variable.
  SECRETS_DIR=./secrets
  bash ./render-engine-conf.sh --templates ./conf.prod --secrets ./secrets --out ./engine-conf \
    --env-file .env --env-file "$HOST_ENV"

  echo "== app credentials"
  # Back-fill ATSAPBX_MEDIA_SIGNING_KEY on stacks deployed before pbx-voicemail
  # 4.2, or replace the public .env.example development literal if present.
  DEV_MEDIA_KEY="ccccccccccccccccccccccccccccccccccccccccccccccccccccccccdddddddd"
  if ! grep -q '^ATSAPBX_MEDIA_SIGNING_KEY=' .env; then
    printf '\nATSAPBX_MEDIA_SIGNING_KEY=%s\n' "$(openssl rand -hex 32)" >> .env
  elif grep -q "^ATSAPBX_MEDIA_SIGNING_KEY=${DEV_MEDIA_KEY}\$" .env; then
    sed -i "s/^ATSAPBX_MEDIA_SIGNING_KEY=.*/ATSAPBX_MEDIA_SIGNING_KEY=$(openssl rand -hex 32)/" .env
  fi
  # .env's ARI/AMI credentials and database passwords from the same secrets
  # (task 1.3). On a stack deployed before 1.3 this replaces its development
  # values in place; every other line of .env is kept. It also writes app.env
  # (.env without the Postgres superuser's settings), the app container's
  # only env file (task 1.7).
  bash ./render-app-env.sh --secrets ./secrets --env-file .env
fi

# No development password stays on the host: the example has served its
# purpose, and a first start of Postgres creates the roles with no password
# (the privileged stage below sets them) instead of the bundled dev one.
rm -f env.example
sed -i "s/ PASSWORD 'devpassword123'/ PASSWORD NULL/" postgres/init/*.sql
leftover="$(grep -rlI --exclude='*.sh' devpassword . 2>/dev/null || true)"
if [ -n "$leftover" ]; then
  echo "refused: a development password remains in: $(echo "$leftover" | tr '\n' ' ')" >&2
  exit 1
fi
PGUSER_NAME="$(grep ^POSTGRES_USER= .env | cut -d= -f2)"

"${COMPOSE[@]}" pull --quiet

# The internal network is pinned (manager.conf permits exactly it). A
# network created before that (D-108) has another subnet: recreate the
# stack's containers and network, keeping its volumes.
NET="${PROJECT}_voip"
WANT_SUBNET="$(hostenv VOIP_SUBNET)"
if HAVE="$(docker network inspect "$NET" --format '{{range .IPAM.Config}}{{.Subnet}} {{end}}' 2>/dev/null)" \
  && [ "${HAVE% }" != "$WANT_SUBNET" ]; then
  echo "== ${NET} is ${HAVE% }, want ${WANT_SUBNET}: recreating (volumes kept)"
  "${COMPOSE[@]}" down --remove-orphans
fi

echo "== database roles (privileged stage)"
# Postgres first, alone; then the role passwords from secrets/, as the
# superuser inside its container (D-101, design D3), before the app and
# Asterisk (re)start with the new credentials. Idempotent.
"${COMPOSE[@]}" up -d --wait --wait-timeout 300 postgres
PG_CID="$("${COMPOSE[@]}" ps -q postgres)"
[ -n "$PG_CID" ] || { echo "postgres container not found" >&2; exit 1; }
DB_ROLE_ARGS=()
# Task 2.6: once OpenBao's static roles own the app roles' passwords, the
# deploy's Agent says so (db_source=static) and the stage leaves them alone.
if [ "$OPENBAO" -eq 1 ] && [ "$(cat "$SECRETS_DIR/db_source")" = static ]; then DB_ROLE_ARGS+=(--static-roles); fi
bash ./set-db-roles.sh --container "$PG_CID" --secrets "$SECRETS_DIR" --superuser "$PGUSER_NAME" "${DB_ROLE_ARGS[@]}"

"${COMPOSE[@]}" up -d --remove-orphans --wait --wait-timeout 300

# Make the engine's projected rows match the platform after every deploy,
# so a new projected column (e.g. 0040's endpoint NAT settings) reaches
# extensions that were projected before it. Idempotent; it only repairs
# divergence.
#
# The CI log is public (the repository is public), and the report names
# tenants, extensions and trunks, so the full report goes to a root-only
# file on the host and only counts are printed. Exit 1 means something
# needs a human decision (an engine row this platform did not write, a
# trunk that lost its secret): the deploy itself succeeded, so warn and
# carry on to the smoke test instead of failing.
echo "== reconcile"
( umask 077; mkdir -p ./logs )
RECON_LOG="./logs/reconcile-$(date -u +%Y%m%dT%H%M%SZ).log"
rc=0
( umask 077; "${COMPOSE[@]}" exec -T app /usr/local/bin/atsap-api pbx reconcile --fix > "$RECON_LOG" 2>&1 ) || rc=$?
summary="$( { grep -E '^(Checked|Repaired) [0-9]+' "$RECON_LOG" || true; } | tr '\n' ' ')"
case "$rc" in
  0) echo "reconcile: ok. ${summary}" ;;
  1) echo "WARNING: reconcile left items needing a human decision. ${summary}(full report on the host: ${STACK_DIR}/${RECON_LOG#./})" ;;
  *) echo "WARNING: reconcile exited ${rc}. ${summary}(full report on the host: ${STACK_DIR}/${RECON_LOG#./})" ;;
esac

echo "== smoke"
for _ in $(seq 1 30); do
  if curl -fsS -o /dev/null "https://${SITE}/readyz"; then break; fi
  sleep 5
done
curl -fsS "https://${SITE}/readyz" >/dev/null
curl -fsS -o /dev/null "https://${SITE}/"
"${COMPOSE[@]}" exec -T postgres psql -U "$PGUSER_NAME" \
  -d atsapbx -tAc "select 'schema '||version||case when dirty then ' DIRTY' else '' end from schema_migrations"
"${COMPOSE[@]}" ps --format '{{.Service}} {{.Status}}'

if [ "$OPENBAO" -eq 1 ]; then
  # D14.5 step 4: ready on OpenBao's values, so the plain copies go. Until
  # here a redeploy of the previous release could still have read them.
  echo "== plain secrets"
  if [ -d secrets ]; then
    find secrets -type f -exec shred -u {} +
    rm -rf secrets
    echo "secrets/ shredded"
  fi
  bash ./render-app-env.sh --openbao --strip-secrets --env-file .env
  [ ! -d engine-conf ] || { find engine-conf -type f -exec shred -u {} +; rm -rf engine-conf; echo "engine-conf/ shredded"; }
fi

# Remove only older AtsaPBX images no container uses (the host is shared,
# and the other stack may run another tag: docker refuses to remove an
# image a container uses). OpenBao's image is tagged by release and kept.
docker images --format '{{.Repository}}:{{.Tag}}' 'ghcr.io/mbaapoh/atsap-*' \
  | grep -v -e ":${TAG}$" -e ':staging$' -e ':buildcache$' -e '/atsap-openbao:' | xargs -r docker rmi >/dev/null 2>&1 || true
echo "deployed ${TAG} to ${ENV_NAME}"
