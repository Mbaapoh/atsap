#!/usr/bin/env bash
# Initialises one stack's OpenBao, once (prod-readiness task 2.2, design
# D14.2, OQ-12, OQ-12b). An owner step, as root on the host, after the
# deploy that started the `openbao` service, from the owner's checkout
# (see bao-configure.sh for the tar | ssh line):
#
#   bash scripts/server/bao-init.sh --env staging|production
#
# production (OQ-12): `operator init` with 3 shares and threshold 2. The
#   shares and the root token are printed ONLY to the owner's terminal
#   (refused when stdin or stdout is not a terminal, so they never reach a
#   pipe, a file or a CI log) and are never written on the host. Then the
#   owner unseals with 2 shares (`docker exec -it <container> bao operator
#   unseal`, twice; the input is hidden) and runs bao-configure.sh --env
#   production, pasting the root token at its hidden prompt; it revokes it.
#
# staging (OQ-12b, accepted weaker posture on staging only): 1 share,
#   threshold 1. The unseal key goes to a root-only file (0400) in the
#   bootstrap's unseal directory (host.env OPENBAO_UNSEAL_DIR, outside the
#   repository and the backups), which the openbao-unsealer sidecar reads
#   on every start of the server. The root token stays in memory: it is
#   passed to bao-configure.sh, which revokes it at the end. Nothing is
#   printed.
#
# Re-running on an initialised server changes nothing.
#
# For the K tests (no host.env): BAO_CONTAINER and BAO_UNSEAL_KEY_FILE
# replace what --env reads; BAO_SECRETS_CIDR and BAO_ISSUER_TOKEN_FILE are
# passed on to bao-configure.sh.
set -euo pipefail

USAGE="usage: bao-init.sh --env staging|production"
ENV_NAME=""
while [ $# -gt 0 ]; do
  case "$1" in
    --env) ENV_NAME="${2:-}"; shift 2 || { echo "$USAGE" >&2; exit 2; } ;;
    *) echo "$USAGE" >&2; exit 2 ;;
  esac
done
case "$ENV_NAME" in staging | production) ;; *) echo "$USAGE" >&2; exit 2 ;; esac
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
die() { echo "bao-init: $*" >&2; exit 1; }

CTR="${BAO_CONTAINER:-}" KEY_FILE="${BAO_UNSEAL_KEY_FILE:-}"
HOST_ENV="${ATSAPBX_ETC_DIR:-/etc/atsapbx}/${ENV_NAME}/host.env"
# OpenBao off for this stack (D-110): refused on every path, overrides or not.
if [ -f "$HOST_ENV" ] && grep -qx 'OPENBAO=off' "$HOST_ENV"; then
  die "refused: OpenBao is off for this stack (host.env OPENBAO=off, D-110)"
fi
if [ -z "$CTR" ] || { [ "$ENV_NAME" = staging ] && [ -z "$KEY_FILE" ]; }; then
  [ -f "$HOST_ENV" ] || die "${HOST_ENV} missing: run bootstrap.sh --env ${ENV_NAME} first"
  hostenv() { awk -v k="$1" 'index($0, k "=") == 1 { v = substr($0, length(k) + 2) } END { print v }' "$HOST_ENV"; }
  if [ -z "$CTR" ]; then
    CTR="$(docker ps -q --filter "label=com.docker.compose.project=$(hostenv COMPOSE_PROJECT_NAME)" \
      --filter label=com.docker.compose.service=openbao)"
  fi
  if [ "$ENV_NAME" = staging ] && [ -z "$KEY_FILE" ]; then
    dir="$(hostenv OPENBAO_UNSEAL_DIR)"
    [ -n "$dir" ] && [ -d "$dir" ] || die "OPENBAO_UNSEAL_DIR missing: re-run bootstrap.sh --env staging"
    KEY_FILE="$dir/unseal.key"
  fi
fi
[ -n "$CTR" ] || die "the openbao container is not running: deploy the stack first"

bao() { docker exec -i "$CTR" bao "$@"; }

status="$(bao status -format=json 2>/dev/null || true)"
[ -n "$status" ] || die "no answer from OpenBao in ${CTR}"
if [ "$(jq -r .initialized <<<"$status")" = true ]; then
  echo "already initialised: nothing to do (sealed: $(jq -r .sealed <<<"$status"))"
  exit 0
fi

if [ "$ENV_NAME" = production ]; then
  [ -t 0 ] && [ -t 1 ] || die "production's shares are printed to a terminal only: run this in an interactive SSH session"
  cat <<'EOF'
== OpenBao production init: 3 unseal key shares, threshold 2 (OQ-12)
The shares and the initial root token appear below, ONCE. Store each share
in a different place (password manager, offline copy, third custodian or
safe); never on a server, in a backup or in GitHub. Clear the terminal's
scrollback afterwards.
EOF
  docker exec -it "$CTR" bao operator init -key-shares=3 -key-threshold=2
  cat <<EOF

Next, on this host:
  1. docker exec -it ${CTR} bao operator unseal    # share 1 (hidden input)
  2. docker exec -it ${CTR} bao operator unseal    # share 2: unsealed
  3. bash ${HERE}/bao-configure.sh --env production
     (paste the root token at its prompt; it is revoked at the end)
EOF
  exit 0
fi

echo "== OpenBao staging init: 1 share, threshold 1 (OQ-12b)"
[ ! -e "$KEY_FILE" ] || die "${KEY_FILE} exists but the server is not initialised: move it away and re-run"
init="$(bao operator init -key-shares=1 -key-threshold=1 -format=json)"
key="$(jq -r '.unseal_keys_b64[0]' <<<"$init")"
root="$(jq -r '.root_token' <<<"$init")"
init=""
[ -n "$key" ] && [ "$key" != null ] && [ -n "$root" ] && [ "$root" != null ] || die "unexpected init answer"
( umask 077; printf '%s\n' "$key" > "${KEY_FILE}.new" )
chmod 0400 "${KEY_FILE}.new"
[ "$(id -u)" -ne 0 ] || chown root:root "${KEY_FILE}.new"
mv -f "${KEY_FILE}.new" "$KEY_FILE"
echo "unseal key written to ${KEY_FILE} (0400)"

# Unseal now rather than wait for the sidecar's next check.
printf '%s' "$key" | bao write -format=json sys/unseal key=- >/dev/null
key=""
for _ in $(seq 1 30); do
  [ "$(bao status -format=json 2>/dev/null | jq -r .sealed)" = false ] && break
  sleep 1
done
[ "$(bao status -format=json 2>/dev/null | jq -r .sealed)" = false ] || die "still sealed after the unseal"
echo "unsealed"

BAO_TOKEN="$root" BAO_CONTAINER="$CTR" bash "$HERE/bao-configure.sh" --env staging
root=""
