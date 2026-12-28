#!/usr/bin/env bash
# Copies one stack's slice-1 secrets into its OpenBao KV, unchanged
# (prod-readiness task 2.4, design D14.5 migration step 2, contract
# deploy/openbao/layout.md). An owner step, as root on the host, after
# bao-configure.sh, from the owner's checkout (see bao-configure.sh for the
# tar | ssh line):
#
#   bash scripts/server/bao-migrate-secrets.sh --env staging|production
#
# Sources (the stack's current values; nothing is generated or rotated):
#   <stack>/secrets/{ari,ami,engine_db,app_db,worker_db,postgres}_password
#   <stack>/.env  ATSAPBX_JWT_KEY, ATSAPBX_JWT_PREVIOUS_KEYS,
#                 ATSAPBX_SMTP_USER, ATSAPBX_SMTP_PASSWORD,
#                 GOOGLE_OIDC_CLIENT_SECRET, ATSAPBX_LICENSE_TOKEN
# An optional value missing from .env is stored as an empty field, which
# the app reads as unset (an empty *_FILE), so every field the Agents'
# templates name exists.
#
# Per KV entry: absent -> written; equal -> left alone (no new version);
# different -> refused, naming the entry, never a value: once migrated,
# OpenBao is the source of truth and a stale file must not overwrite it.
# Refuses before writing anything if .env and secrets/ disagree (an
# interrupted rotation) or a rotation is pending.
#
# On success writes /etc/atsapbx/<env>/openbao-migrated (not secret,
# root's 0644, outside the deploy user's reach, like host.env):
# from then on deploy.sh runs the stack from OpenBao (the app's Agent, the
# deploy's one-shot Agent) and, once /readyz is ready, shreds secrets/ and
# the secret lines of .env (D14.5 steps 3 and 4).
#
# A root token is needed to write: BAO_TOKEN, or production's hidden
# prompt, or on staging one generated with the on-host unseal key (OQ-12b;
# the same ceremony as the runbook's, one share). It is revoked at the end.
# Values travel through the environment of `docker exec` and its stdin,
# never a command line, and nothing here prints a secret.
#
# For the K tests (no host.env): BAO_CONTAINER and BAO_STACK_DIR replace
# what --env reads, ATSAPBX_ETC_DIR replaces /etc/atsapbx; BAO_ADDR, if
# set, is passed into the container.
set -euo pipefail

USAGE="usage: bao-migrate-secrets.sh --env staging|production [--keep-root-token]"
ENV_NAME="" KEEP_ROOT=0
while [ $# -gt 0 ]; do
  case "$1" in
    --env) ENV_NAME="${2:-}"; shift 2 || { echo "$USAGE" >&2; exit 2; } ;;
    --keep-root-token) KEEP_ROOT=1; shift ;;
    *) echo "$USAGE" >&2; exit 2 ;;
  esac
done
case "$ENV_NAME" in staging | production) ;; *) echo "$USAGE" >&2; exit 2 ;; esac

die() { echo "bao-migrate-secrets: $*" >&2; exit 1; }

CTR="${BAO_CONTAINER:-}" STACK_DIR="${BAO_STACK_DIR:-}" KEY_FILE=""
ETC_ENV_DIR="${ATSAPBX_ETC_DIR:-/etc/atsapbx}/${ENV_NAME}"
HOST_ENV="${ETC_ENV_DIR}/host.env"
if [ -f "$HOST_ENV" ]; then
  hostenv() { awk -v k="$1" 'index($0, k "=") == 1 { v = substr($0, length(k) + 2) } END { print v }' "$HOST_ENV"; }
  : "${STACK_DIR:=$(hostenv STACK_DIR)}"
  if [ -z "$CTR" ]; then
    CTR="$(docker ps -q --filter "label=com.docker.compose.project=$(hostenv COMPOSE_PROJECT_NAME)" \
      --filter label=com.docker.compose.service=openbao)"
  fi
  [ "$ENV_NAME" != staging ] || [ -z "$(hostenv OPENBAO_UNSEAL_DIR)" ] || KEY_FILE="$(hostenv OPENBAO_UNSEAL_DIR)/unseal.key"
fi
[ -n "$CTR" ] || die "no OpenBao container (--env, or BAO_CONTAINER)"
[ -n "$STACK_DIR" ] && [ -d "$STACK_DIR" ] || die "no stack directory (--env, or BAO_STACK_DIR)"
SECRETS="$STACK_DIR/secrets" ENV_FILE="$STACK_DIR/.env" MARKER="${ETC_ENV_DIR}/openbao-migrated"
[ -d "$ETC_ENV_DIR" ] || die "${ETC_ENV_DIR} missing: run bootstrap.sh --env ${ENV_NAME} first"

# --- Sources, checked before any token is made --------------------------

[ ! -d "$SECRETS/.rotation" ] || die "a secret rotation is pending: finish it first (rotate-engine-secrets.sh)"
[ -f "$ENV_FILE" ] || die "${ENV_FILE} missing"
if [ ! -d "$SECRETS" ]; then
  [ -f "$MARKER" ] && { echo "already migrated: ${SECRETS} is gone (shredded by a deploy); nothing to do"; exit 0; }
  die "${SECRETS} missing and the stack was never migrated"
fi

# env_value <key>: the value compose would read: the last line wins, and one
# pair of surrounding quotes is dropped (render-app-env.sh writes none).
env_value() {
  awk -v k="$1" 'index($0, k "=") == 1 { v = substr($0, length(k) + 2) }
    END { if (v ~ /^".*"$/ || v ~ /^\x27.*\x27$/) v = substr(v, 2, length(v) - 2); printf "%s", v }' "$ENV_FILE"
}
file_value() {
  local f="$SECRETS/$1" v
  [ -s "$f" ] || die "secret $1 missing in ${SECRETS}"
  v="$(cat "$f")"
  [ "${#v}" -ge 32 ] && [[ "$v" =~ ^[A-Za-z0-9_-]+$ ]] || die "secret $1 is malformed"
  printf '%s' "$v"
}

ARI="$(file_value ari_password)"
AMI="$(file_value ami_password)"
ENGINE_DB="$(file_value engine_db_password)"
APP_DB="$(file_value app_db_password)"
WORKER_DB="$(file_value worker_db_password)"
PG="$(file_value postgres_password)"
JWT="$(env_value ATSAPBX_JWT_KEY)"
[ -n "$JWT" ] || die ".env has no ATSAPBX_JWT_KEY"

# .env must say what secrets/ says (render-app-env.sh made them equal; a
# difference means a rotation stopped half-way).
[ "$(env_value ARI_PASSWORD)" = "$ARI" ] || die ".env ARI_PASSWORD differs from secrets/ari_password: finish the rotation first"
[ "$(env_value AMI_PASSWORD)" = "$AMI" ] || die ".env AMI_PASSWORD differs from secrets/ami_password: finish the rotation first"
case "$(env_value DATABASE_URL)" in
  "postgres://atsapbx_app:${APP_DB}@"*) ;;
  *) die ".env DATABASE_URL does not carry secrets/app_db_password: finish the rotation first" ;;
esac
case "$(env_value DATABASE_WORKER_URL)" in
  "postgres://atsap_outbox_worker:${WORKER_DB}@"*) ;;
  *) die ".env DATABASE_WORKER_URL does not carry secrets/worker_db_password: finish the rotation first" ;;
esac

# --- Token -----------------------------------------------------------------

bao() {
  local env=(-e BAO_TOKEN)
  [ -z "${BAO_ADDR:-}" ] || env+=(-e BAO_ADDR)
  docker exec -i "${env[@]}" "$CTR" bao "$@"
}

status="$(docker exec "$CTR" bao status -format=json 2>/dev/null || true)"
[ "$(jq -r '.initialized // false' <<<"$status" 2>/dev/null)" = true ] || die "OpenBao is not initialised: run bao-init.sh first"
[ "$(jq -r '.sealed' <<<"$status")" = false ] || die "OpenBao is sealed: unseal it first"

# root_from_key <key file>: a root token from the unauthenticated
# sys/generate-root endpoints with staging's single unseal key share.
root_from_key() {
  local att otp nonce enc b64 tok i out=""
  att="$(docker exec "$CTR" bao write -format=json -f sys/generate-root/attempt 2>/dev/null)" \
    || die "a root generation is already in progress: cancel it (bao operator generate-root -cancel)"
  otp="$(jq -r .data.otp <<<"$att")" nonce="$(jq -r .data.nonce <<<"$att")"
  if ! enc="$(tr -d '\n' < "$1" | docker exec -i "$CTR" bao write -format=json sys/generate-root/update \
    nonce="$nonce" key=- | jq -er .data.encoded_token)"; then
    # Leave no attempt open, or every later run stops at "in progress".
    docker exec "$CTR" bao operator generate-root -cancel >/dev/null 2>&1 || true
    die "root token generation with the unseal key failed (attempt cancelled)"
  fi
  b64="$enc"
  while [ $(( ${#b64} % 4 )) -ne 0 ]; do b64+="="; done
  enc="$(printf '%s' "$b64" | base64 -d | od -An -v -tx1 | tr -d ' \n')"
  tok="$(printf '%s' "$otp" | od -An -v -tx1 | tr -d ' \n')"
  for ((i = 0; i < ${#enc}; i += 2)); do
    printf -v out '%s\\x%02x' "$out" $(( 0x${enc:i:2} ^ 0x${tok:i:2} ))
  done
  printf '%b' "$out"
}

if [ -z "${BAO_TOKEN:-}" ]; then
  if [ "$ENV_NAME" = staging ] && [ -n "$KEY_FILE" ] && [ -r "$KEY_FILE" ]; then
    BAO_TOKEN="$(root_from_key "$KEY_FILE")"
    echo "== root token generated with staging's unseal key (revoked at the end)"
  else
    [ -t 0 ] || die "BAO_TOKEN is not set and there is no terminal to ask for it"
    read -rsp "Root token (input hidden): " BAO_TOKEN; echo
  fi
fi
export BAO_TOKEN
[ -n "$BAO_TOKEN" ] || die "empty token"
self="$(bao token lookup -format=json 2>/dev/null)" || die "the token is not valid"
jq -e '.data.policies | index("root")' <<<"$self" >/dev/null || die "the token is not a root token"
revoke() {
  rm -f "${ERR_FILE:-}"
  if [ "$KEEP_ROOT" -eq 0 ] && [ -n "${BAO_TOKEN:-}" ]; then
    bao token revoke -self >/dev/null 2>&1 || echo "WARNING: could not revoke the root token" >&2
  fi
}
trap revoke EXIT

# --- Entries ---------------------------------------------------------------

# Each entry: <path> then <field>=<shell variable> pairs. The JSON is built
# by jq from the environment, so no value is ever an argument.
SMTP_USER="$(env_value ATSAPBX_SMTP_USER)" SMTP_PASSWORD="$(env_value ATSAPBX_SMTP_PASSWORD)"
GOOGLE="$(env_value GOOGLE_OIDC_CLIENT_SECRET)" LICENCE="$(env_value ATSAPBX_LICENSE_TOKEN)"
JWT_PREV="$(env_value ATSAPBX_JWT_PREVIOUS_KEYS)"
export ARI AMI ENGINE_DB APP_DB WORKER_DB PG JWT JWT_PREV SMTP_USER SMTP_PASSWORD GOOGLE LICENCE
ENTRIES=(
  "app/jwt private_key=JWT previous_keys=JWT_PREV"
  "app/smtp user=SMTP_USER password=SMTP_PASSWORD"
  "app/google_oidc client_secret=GOOGLE"
  "app/licence token=LICENCE"
  "app/database app_password=APP_DB worker_password=WORKER_DB"
  "engine/ari password=ARI"
  "engine/ami password=AMI"
  "engine/asterisk_engine password=ENGINE_DB"
  "deploy/postgres password=PG"
)

want_json() { # <field=VAR>...: the entry's data as compact, key-sorted JSON
  local filter="{" sep="" pair
  for pair in "$@"; do filter+="${sep}\"${pair%%=*}\": env.${pair#*=}"; sep=", "; done
  jq -cnS "${filter}}"
}

echo "== KV atsapbx/ (values unchanged; nothing printed)"
# Pass 1: compare every entry, so a conflict refuses before any write.
declare -A WANT ACTION
ERR_FILE="$(mktemp)"
for e in "${ENTRIES[@]}"; do
  read -r path pairs <<<"$e"
  # shellcheck disable=SC2086 # pairs is a list of words
  WANT[$path]="$(want_json $pairs)"
  rc=0
  have="$(bao kv get -format=json -mount=atsapbx "$path" 2>"$ERR_FILE")" || rc=$?
  if [ "$rc" -ne 0 ]; then
    # Exit 2 is both "no value" and "permission denied": only the first
    # means absent. Anything else stops here, before any write.
    grep -q '^No value found at ' "$ERR_FILE" \
      || die "atsapbx/${path}: read failed (exit ${rc}): $(head -n 3 "$ERR_FILE" | tr '\n' ' ')- nothing written"
    ACTION[$path]="write"
  elif [ "$(jq -cS '.data.data' <<<"$have")" = "${WANT[$path]}" ]; then
    ACTION[$path]="equal"
  else
    die "atsapbx/${path} already holds other values: OpenBao is the source of truth once migrated (not overwritten; nothing written)"
  fi
done
for e in "${ENTRIES[@]}"; do
  path="${e%% *}"
  if [ "${ACTION[$path]}" = equal ]; then
    echo "atsapbx/${path}: unchanged"
  else
    printf '%s' "${WANT[$path]}" | bao kv put -mount=atsapbx "$path" - >/dev/null
    [ "$(bao kv get -format=json -mount=atsapbx "$path" | jq -cS '.data.data')" = "${WANT[$path]}" ] \
      || die "atsapbx/${path}: read-back differs after the write"
    echo "atsapbx/${path}: written"
  fi
done
unset WANT

umask 022
printf 'migrated %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" > "${MARKER}.new"
mv -f "${MARKER}.new" "$MARKER"
echo "== ${MARKER} written: the next deploy runs from OpenBao and then shreds secrets/ and .env's secret lines"
if [ "$KEEP_ROOT" -eq 0 ]; then
  bao token revoke -self >/dev/null
  if bao token lookup >/dev/null 2>&1; then die "the root token still works after revocation"; fi
  echo "root token revoked"
fi
BAO_TOKEN=""
echo "migrated"
