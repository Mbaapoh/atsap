#!/usr/bin/env bash
# Configures one stack's OpenBao (prod-readiness task 2.3, design D14.3,
# D14.4, contract deploy/openbao/layout.md). Idempotent: every run converges
# the server to the same state. Run as root on the host, from the owner's
# checkout (the policies come from deploy/openbao/policies next to it):
#
#   tar -czf - scripts/server/bao-configure.sh scripts/server/bao-init.sh deploy/openbao \
#     | ssh root@<host> 'rm -rf /root/atsapbx-bao && mkdir -m 0700 /root/atsapbx-bao &&
#         tar -C /root/atsapbx-bao -xzf - && bash /root/atsapbx-bao/scripts/server/bao-configure.sh --env production'
#
# It needs a root token: the init root token (staging: bao-init.sh passes
# it in memory; production: the owner pastes it at the hidden prompt) or,
# later, one from `bao operator generate-root` with the owner's shares
# (runbook). The token is read from BAO_TOKEN or the prompt, handed to the
# bao CLI in the server container through the environment (never on a
# command line), and REVOKED at the end of the run, so no root token
# survives configuration. Nothing here prints a token, key or secret.
#
# It converges:
#   - the seven policies of deploy/openbao/policies (refusing a file that
#     names sys/auth: no auth method may be enabled by a policy, D-109);
#   - auth methods: token and approle only (anything else refused, D-109);
#   - KV v2 at atsapbx/, the database engine at database/ (its connection
#     and static roles are task 2.6), Transit at transit/ with the key
#     atsapbx-storage-kek (aes256-gcm96, exportable=false,
#     allow_plaintext_backup=false, deletion_allowed=false; an existing key
#     with other settings is refused, never altered);
#   - the AppRoles app, deploy, rotate, backup, coturn, alerting: each bound
#     to its own policy, secret_id_bound_cidrs and token_bound_cidrs = the
#     stack's secrets network, token TTL 1 h renewable to 24 h, secret_id TTL
#     7 days (deploy: 15 minutes, one use);
#   - the issuer periodic token (policy issuer, period 72 h, renewed every
#     12 h by bootstrap.sh's timer) in <stack>/openbao/issuer.token (0600,
#     the deploy user's); a still-valid one is kept and renewed.
#
#   bao-configure.sh --env staging|production [--keep-root-token]
#
# For the K tests (no host.env): BAO_CONTAINER, BAO_SECRETS_CIDR and
# BAO_ISSUER_TOKEN_FILE replace what --env reads; BAO_ADDR, if set, is
# passed into the container (a dev-mode server's http address).
# --keep-root-token skips the revocation (tests only).
set -euo pipefail

USAGE="usage: bao-configure.sh [--env staging|production] [--keep-root-token]"
ENV_NAME="" KEEP_ROOT=0
while [ $# -gt 0 ]; do
  case "$1" in
    --env) ENV_NAME="${2:-}"; shift 2 || { echo "$USAGE" >&2; exit 2; } ;;
    --keep-root-token) KEEP_ROOT=1; shift ;;
    *) echo "$USAGE" >&2; exit 2 ;;
  esac
done
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
POLICIES="${BAO_POLICIES_DIR:-$HERE/../../deploy/openbao/policies}"
CONSUMERS=(app deploy rotate backup issuer coturn alerting)
ROLES=(app deploy rotate backup coturn alerting)
KEK=atsapbx-storage-kek

die() { echo "bao-configure: $*" >&2; exit 1; }

CTR="${BAO_CONTAINER:-}" CIDR="${BAO_SECRETS_CIDR:-}" ISSUER_FILE="${BAO_ISSUER_TOKEN_FILE:-}" ISSUER_OWNER=""
if [ -n "$ENV_NAME" ]; then
  case "$ENV_NAME" in staging | production) ;; *) echo "$USAGE" >&2; exit 2 ;; esac
  # OpenBao off for this stack (D-110): refused on every path, overrides or not.
  if grep -qsx 'OPENBAO=off' "${ATSAPBX_ETC_DIR:-/etc/atsapbx}/${ENV_NAME}/host.env"; then
    die "refused: OpenBao is off for this stack (host.env OPENBAO=off, D-110)"
  fi
fi
if [ -n "$ENV_NAME" ] && { [ -z "$CTR" ] || [ -z "$CIDR" ] || [ -z "$ISSUER_FILE" ]; }; then
  HOST_ENV="${ATSAPBX_ETC_DIR:-/etc/atsapbx}/${ENV_NAME}/host.env"
  [ -f "$HOST_ENV" ] || die "${HOST_ENV} missing: run bootstrap.sh --env ${ENV_NAME} first"
  hostenv() { awk -v k="$1" 'index($0, k "=") == 1 { v = substr($0, length(k) + 2) } END { print v }' "$HOST_ENV"; }
  STACK_DIR="$(hostenv STACK_DIR)"
  : "${CIDR:=$(hostenv SECRETS_SUBNET)}"
  : "${ISSUER_FILE:=${STACK_DIR}/openbao/issuer.token}"
  ISSUER_OWNER="$(stat -c '%U:%G' "$STACK_DIR")"
  if [ -z "$CTR" ]; then
    CTR="$(docker ps -q --filter "label=com.docker.compose.project=$(hostenv COMPOSE_PROJECT_NAME)" \
      --filter label=com.docker.compose.service=openbao)"
  fi
fi
[ -n "$CTR" ] || die "no OpenBao container (--env, or BAO_CONTAINER)"
[[ "$CIDR" =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}/[0-9]{1,2}$ ]] || die "the secrets network CIDR is missing or invalid (SECRETS_SUBNET)"
[ -n "$ISSUER_FILE" ] || die "no issuer token file (--env, or BAO_ISSUER_TOKEN_FILE)"
[ -d "$POLICIES" ] || die "policy directory ${POLICIES} missing"

if [ -z "${BAO_TOKEN:-}" ]; then
  [ -t 0 ] || die "BAO_TOKEN is not set and there is no terminal to ask for it"
  read -rsp "Root token (input hidden): " BAO_TOKEN; echo
fi
export BAO_TOKEN
[ -n "$BAO_TOKEN" ] || die "empty token"

# bao <args>: the bao CLI in the server container, the token from the
# environment (docker exec -e NAME copies the value; it is on no command
# line). Its output is never a token unless asked with -field=token.
bao() {
  local env=(-e BAO_TOKEN)
  [ -z "${BAO_ADDR:-}" ] || env+=(-e BAO_ADDR)
  docker exec -i "${env[@]}" "$CTR" bao "$@"
}
# bao_as <token> <args>: the same with another token.
bao_as() { local t="$1"; shift; BAO_TOKEN="$t" bao "$@"; }

echo "== OpenBao: unsealed, token is root"
status="$(bao status -format=json 2>/dev/null || true)"
[ "$(jq -r '.initialized // false' <<<"$status" 2>/dev/null)" = true ] || die "not initialised: run bao-init.sh first"
[ "$(jq -r '.sealed' <<<"$status")" = false ] || die "sealed: unseal it first"
self="$(bao token lookup -format=json 2>/dev/null)" || die "the token is not valid"
jq -e '.data.policies | index("root")' <<<"$self" >/dev/null || die "the token is not a root token"
root_accessor="$(jq -r .data.accessor <<<"$self")"

echo "== policies"
for c in "${CONSUMERS[@]}"; do
  [ -f "$POLICIES/$c.hcl" ] || die "policy file $c.hcl missing"
  ! grep -qE '"sys/auth' "$POLICIES/$c.hcl" || die "$c.hcl names sys/auth (D-109: no policy may enable an auth method)"
  bao policy write "$c" - < "$POLICIES/$c.hcl" >/dev/null
done
for p in $(bao policy list -format=json | jq -r '.[]'); do
  case " root default ${CONSUMERS[*]} " in *" $p "*) ;; *) echo "WARNING: policy $p is not in the contract" ;; esac
done

echo "== auth methods: token and approle only"
auths="$(bao auth list -format=json)"
jq -e 'has("approle/")' <<<"$auths" >/dev/null || bao auth enable approle >/dev/null
others="$(bao auth list -format=json | jq -r 'keys[] | select(. != "token/" and . != "approle/")')"
[ -z "$others" ] || die "unexpected auth method(s) enabled: ${others//$'\n'/ } (D-109 allows token and approle only)"
[ "$(bao auth list -format=json | jq -r '."approle/".type')" = approle ] || die "approle/ is not the approle method"

echo "== secrets engines"
mounts="$(bao secrets list -format=json)"
ensure_mount() { # <path> <type> <enable args...>
  local path="$1" type="$2"; shift 2
  local have
  have="$(jq -r --arg p "$path/" '.[$p].type // ""' <<<"$mounts")"
  if [ -z "$have" ]; then bao secrets enable -path="$path" "$@" >/dev/null
  elif [ "$have" != "$type" ]; then die "$path/ is a $have mount, want $type"
  fi
}
ensure_mount atsapbx kv -version=2 kv
[ "$(bao secrets list -format=json | jq -r '."atsapbx/".options.version')" = 2 ] || die "atsapbx/ is not KV version 2"
ensure_mount database database database
ensure_mount transit transit transit

echo "== Transit key ${KEK}"
if ! key="$(bao read -format=json "transit/keys/$KEK" 2>/dev/null)"; then
  bao write -f "transit/keys/$KEK" type=aes256-gcm96 exportable=false allow_plaintext_backup=false >/dev/null
fi
bao write "transit/keys/$KEK/config" deletion_allowed=false >/dev/null
key="$(bao read -format=json "transit/keys/$KEK")"
for want in type=aes256-gcm96 exportable=false allow_plaintext_backup=false deletion_allowed=false; do
  got="$(jq -r --arg f "${want%%=*}" '.data[$f] | tostring' <<<"$key")"
  [ "$got" = "${want#*=}" ] || die "transit/keys/$KEK has ${want%%=*}=$got, want ${want#*=} (not altered: decide in the runbook)"
done

echo "== AppRoles bound to ${CIDR}"
for r in "${ROLES[@]}"; do
  ttl=168h uses=0
  [ "$r" != deploy ] || { ttl=15m; uses=1; }
  bao write "auth/approle/role/$r" token_policies="$r" token_ttl=1h token_max_ttl=24h \
    secret_id_ttl="$ttl" secret_id_num_uses="$uses" bind_secret_id=true \
    secret_id_bound_cidrs="$CIDR" token_bound_cidrs="$CIDR" token_type=service >/dev/null
done
for r in $(bao list -format=json auth/approle/role 2>/dev/null | jq -r '.[]'); do
  case " ${ROLES[*]} " in *" $r "*) ;; *) echo "WARNING: AppRole $r is not in the contract" ;; esac
done

echo "== issuer token ${ISSUER_FILE}"
issuer=""
if [ -s "$ISSUER_FILE" ]; then
  issuer="$(cat "$ISSUER_FILE")"
  if bao_as "$issuer" token lookup -format=json 2>/dev/null | jq -e '.data.policies | index("issuer")' >/dev/null \
    && bao_as "$issuer" token renew >/dev/null 2>&1; then
    echo "kept the valid issuer token (renewed)"
  else
    issuer=""
  fi
fi
if [ -z "$issuer" ]; then
  issuer="$(bao token create -orphan -policy=issuer -period=72h -display-name=issuer -field=token)"
  [ -n "$issuer" ] || die "issuer token creation returned nothing"
  install -d -m 0700 "$(dirname "$ISSUER_FILE")"
  ( umask 077; printf '%s\n' "$issuer" > "${ISSUER_FILE}.new" )
  chmod 0600 "${ISSUER_FILE}.new"
  if [ -n "$ISSUER_OWNER" ]; then chown "$ISSUER_OWNER" "${ISSUER_FILE}.new" "$(dirname "$ISSUER_FILE")"; fi
  mv -f "${ISSUER_FILE}.new" "$ISSUER_FILE"
  echo "wrote a new issuer token (0600)"
fi
issuer=""

if [ "$KEEP_ROOT" -eq 1 ]; then
  echo "== root token kept (--keep-root-token: tests only)"
else
  echo "== revoking the root token (accessor ${root_accessor})"
  bao token revoke -self >/dev/null
  if bao token lookup >/dev/null 2>&1; then die "the root token still works after revocation"; fi
  echo "root token revoked: later changes need 'bao operator generate-root' (runbook)"
fi
unset BAO_TOKEN
echo "configured"
