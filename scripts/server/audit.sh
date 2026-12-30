#!/usr/bin/env bash
# Slice-1 gate audit (prod-readiness task 1.7, coverage.md "no_dev_password").
# Run as root on the host, after a deploy:
#
#   sudo bash scripts/server/audit.sh --env staging|production [--deploy-user <name>]
#
# Fails (exit 1) naming the offending path or container, never a value, if:
#   - `devpassword` is in a rendered engine config (engine-conf/), .env,
#     app.env, or the environment of a running container of this stack;
#   - a file in secrets/ is not 0600 or not owned by the deploy user
#     (deploy for staging, deploy-prod for production), or secrets/ is not 0700;
#   - host.env is not root-owned;
#   - this stack's containers publish AMI 5038, ARI/HTTP 8088, Postgres 5432
#     or NATS 4222/8222 on a non-loopback host address.
#
# On a stack running from OpenBao (/etc/atsapbx/<env>/openbao-migrated,
# task 2.4, D14.5 step 4) it also enforces no_plain_secrets_on_disk:
#   - secrets/ and the on-disk engine-conf/ are gone (the engine
#     configuration is on the tmpfs /run/atsapbx/<env>/engine-conf);
#   - .env, app.env and every container's environment hold no non-empty
#     ARI/AMI/SMTP/Postgres password, JWT key, Google client secret or
#     licence token, and no database URL with a password in it.
#
# Known exception, deliberately not scanned: the Docker image store. The
# atsap-core image still bakes core/conf (development values) under the bind
# mounts that shadow them at run time. Follow-up (prod-readiness design, "As
# built 1.3"): stop baking core/conf into the image, then scan it here.
#
# ATSAPBX_ETC_DIR and ATSAPBX_AUDIT_ROOT_USER are for the K tests.
set -euo pipefail

USAGE="usage: audit.sh --env staging|production [--deploy-user <name>]"
ENV_ARG="" DEPLOY_USER=""
while [ $# -gt 0 ]; do
  case "$1" in
    --env) ENV_ARG="${2:-}"; shift 2 || { echo "$USAGE" >&2; exit 2; } ;;
    --deploy-user) DEPLOY_USER="${2:-}"; shift 2 || { echo "$USAGE" >&2; exit 2; } ;;
    *) echo "$USAGE" >&2; exit 2 ;;
  esac
done
case "$ENV_ARG" in
  staging) : "${DEPLOY_USER:=deploy}" ;;
  production) : "${DEPLOY_USER:=deploy-prod}" ;;
  *) echo "$USAGE" >&2; exit 2 ;;
esac
ROOT_USER="${ATSAPBX_AUDIT_ROOT_USER:-root}"
HOST_ENV="${ATSAPBX_ETC_DIR:-/etc/atsapbx}/${ENV_ARG}/host.env"
OPENBAO=0
[ ! -f "${ATSAPBX_ETC_DIR:-/etc/atsapbx}/${ENV_ARG}/openbao-migrated" ] || OPENBAO=1
RUN_DIR="${ATSAPBX_RUN_DIR:-/run/atsapbx/${ENV_ARG}}"
[ -f "$HOST_ENV" ] || { echo "audit: ${HOST_ENV} missing: not a bootstrapped host" >&2; exit 2; }
hostenv() { awk -v k="$1" 'index($0, k "=") == 1 { v = substr($0, length(k) + 2) } END { print v }' "$HOST_ENV"; }
STACK_DIR="$(hostenv STACK_DIR)"
PROJECT="$(hostenv COMPOSE_PROJECT_NAME)"
[ -d "$STACK_DIR" ] && [ -n "$PROJECT" ] || { echo "audit: host.env lacks a usable STACK_DIR or COMPOSE_PROJECT_NAME" >&2; exit 2; }

FAILS=0
bad() { echo "FAIL $*"; FAILS=$((FAILS + 1)); }

# 1. No dev password or dev media signing literal in rendered files (path only, never value).
DEV_MEDIA_KEY='ccccccccccccccccccccccccccccccccdddddddddddddddddddddddddddddddd'
check_dev_files() {
  local f
  for f in "$STACK_DIR/.env" "$STACK_DIR/app.env"; do
    [ -f "$f" ] || { bad "missing: $f"; continue; }
    ! grep -q devpassword "$f" || bad "devpassword in $f"
    ! grep -qi "$DEV_MEDIA_KEY" "$f" || bad "dev media signing key literal in $f"
  done
  local conf="$STACK_DIR/engine-conf"
  [ "$OPENBAO" -eq 0 ] || conf="$RUN_DIR/engine-conf"
  if [ -d "$conf" ]; then
    while IFS= read -r f; do
      ! grep -q devpassword "$f" || bad "devpassword in $f"
    done < <(find "$conf" -type f)
  else
    bad "missing: $conf"
  fi
}

# Secret keys a stack on OpenBao must not carry anywhere but the Agents'
# tmpfs files (a non-empty value is a finding; the name alone is not).
PLAIN_RE='^(ARI_PASSWORD|AMI_PASSWORD|POSTGRES_PASSWORD|ATSAPBX_JWT_KEY|ATSAPBX_JWT_PREVIOUS_KEYS|ATSAPBX_MEDIA_SIGNING_KEY|ATSAPBX_SMTP_PASSWORD|GOOGLE_OIDC_CLIENT_SECRET|ATSAPBX_LICENSE_TOKEN)=.+'
URL_RE='postgres(ql)?://[^:/@]+:[^@]+@'
# plain_in <label> <file>: names each offending key, never a value.
plain_in() {
  local keys
  keys="$( { grep -oE "$PLAIN_RE" "$2" || true; } | cut -d= -f1 | sort -u | tr '\n' ' ')"
  [ -z "$keys" ] || bad "plain secret(s) in $1: ${keys% }"
  ! grep -qE "$URL_RE" "$2" || bad "a database URL with a password in $1"
}

# 1b. no_plain_secrets_on_disk (OpenBao stacks only).
check_no_plain_secrets() {
  [ "$OPENBAO" -eq 1 ] || return 0
  [ ! -e "$STACK_DIR/secrets" ] || bad "no_plain_secrets_on_disk: $STACK_DIR/secrets still exists"
  [ ! -e "$STACK_DIR/engine-conf" ] || bad "no_plain_secrets_on_disk: $STACK_DIR/engine-conf still exists (engine configuration belongs on $RUN_DIR)"
  local f
  for f in "$STACK_DIR/.env" "$STACK_DIR/app.env"; do
    [ ! -f "$f" ] || plain_in "$f" "$f"
  done
}

# 2. Secret files: 0600, owned by the deploy user; host.env root-owned.
check_modes() {
  local d="$STACK_DIR/secrets" f
  if [ "$OPENBAO" -eq 0 ]; then
    [ -d "$d" ] || { bad "missing: $d"; return; }
    [ "$(stat -c '%a %U' "$d")" = "700 ${DEPLOY_USER}" ] || bad "$d is not 0700 ${DEPLOY_USER}"
    while IFS= read -r f; do
      [ "$(stat -c '%a' "$f")" = 600 ] || bad "$f is not 0600"
      [ "$(stat -c '%U' "$f")" = "$DEPLOY_USER" ] || bad "$f is not owned by ${DEPLOY_USER}"
    done < <(find "$d" -type f)
  fi
  [ "$(stat -c '%U' "$HOST_ENV")" = "$ROOT_USER" ] || bad "$HOST_ENV is not owned by ${ROOT_USER}"
  [ "$(stat -c '%a' "$HOST_ENV")" = 644 ] || bad "$HOST_ENV is not 0644"
  # The legacy copy in the deploy-owned stack directory could be replaced
  # by the deploy user; bootstrap removes it once this layout is deployed.
  [ ! -e "$STACK_DIR/host.env" ] || bad "a legacy copy remains at $STACK_DIR/host.env (re-run bootstrap)"
}

# 3. Running containers of this stack: environment and published ports.
check_containers() {
  local cid name envs
  local -a cids
  mapfile -t cids < <(docker ps -q --filter "label=com.docker.compose.project=${PROJECT}")
  [ "${#cids[@]}" -gt 0 ] && [ -n "${cids[0]}" ] || { bad "no running container for project ${PROJECT}"; return; }
  for cid in "${cids[@]}"; do
    name="$(docker inspect --format '{{.Name}}' "$cid")"; name="${name#/}"
    envs="$(docker inspect --format '{{range .Config.Env}}{{println .}}{{end}}' "$cid")"
    case "$envs" in *devpassword*) bad "devpassword in the environment of container ${name}" ;; esac
    case "$envs" in *"$DEV_MEDIA_KEY"*) bad "dev media signing key literal in the environment of container ${name}" ;; esac
    if [ "$OPENBAO" -eq 1 ]; then
      printf '%s\n' "$envs" > "$TMPOUT"
      plain_in "the environment of container ${name}" "$TMPOUT"
      : > "$TMPOUT"
    fi
    # "<port>/<proto> <host ip>" per binding; loopback is not a host interface for the world.
    docker inspect --format '{{range $p, $bs := .HostConfig.PortBindings}}{{range $bs}}{{$p}} {{.HostIp}}{{println}}{{end}}{{end}}' "$cid" \
      | while read -r port ip; do
        case "${port%%/*}" in
          5038 | 8088 | 5432 | 4222 | 8222)
            case "$ip" in 127.* | ::1) ;; *) echo "FAIL container ${name} publishes internal port ${port} on ${ip:-all interfaces}" ;; esac ;;
        esac
      done | { grep . || true; } > "$TMPOUT"
    if [ -s "$TMPOUT" ]; then
      cat "$TMPOUT"; FAILS=$((FAILS + $(wc -l < "$TMPOUT")))
    fi
  done
}
TMPOUT="$(mktemp)"; trap 'rm -f "$TMPOUT"' EXIT

check_dev_files
check_no_plain_secrets
check_modes
check_containers

if [ "$FAILS" -gt 0 ]; then
  echo "audit: ${FAILS} failure(s) (${ENV_ARG})" >&2
  exit 1
fi
# Where the secrets live (D-110): OpenBao, or root-only files on the host
# (OpenBao off by the install's choice, or not migrated yet).
if [ "$OPENBAO" -eq 1 ]; then
  SECRETS_MODE="secrets: OpenBao"
elif [ "$(hostenv OPENBAO)" = off ]; then
  SECRETS_MODE="secrets: plain (OpenBao off, D-110)"
else
  SECRETS_MODE="secrets: plain (OpenBao not migrated yet)"
fi
echo "audit: ok (${ENV_ARG}): no dev password, secret modes, host.env owner, no internal port published$([ "$OPENBAO" -eq 0 ] || echo ", no_plain_secrets_on_disk"); ${SECRETS_MODE}"
