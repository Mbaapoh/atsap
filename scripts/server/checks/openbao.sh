#!/usr/bin/env bash
# Slice-2 S checks for a stack's OpenBao (prod-readiness tasks 2.2, 2.3;
# coverage.md "operations/secrets-management"). Run on the host as root:
#
#   sudo bash scripts/server/checks/openbao.sh --env staging|production
#
# Checks, printing no token, key or secret:
#   - the server is initialised and unsealed (staging: by its sidecar);
#   - 8200 is published on no host address;
#   - a container on Docker's default network cannot reach 8200;
#   - a container on the stack's `secrets` network reaches it over TLS for
#     openbao.internal with the stack's CA (and refuses an untrusted one).
# Auth methods (token and approle only, D-109) are checked by
# bao-configure.sh on every run: no machine policy may read sys/auth.
# Exit 1 on any failure.
set -euo pipefail
USAGE="usage: openbao.sh --env staging|production"
[ "${1:-}" = --env ] && [ "$#" -eq 2 ] || { echo "$USAGE" >&2; exit 2; }
case "$2" in staging | production) ;; *) echo "$USAGE" >&2; exit 2 ;; esac
HOST_ENV="${ATSAPBX_ETC_DIR:-/etc/atsapbx}/$2/host.env"
[ -f "$HOST_ENV" ] || { echo "openbao: ${HOST_ENV} missing" >&2; exit 2; }
hostenv() { awk -v k="$1" 'index($0, k "=") == 1 { v = substr($0, length(k) + 2) } END { print v }' "$HOST_ENV"; }
PROJECT="$(hostenv COMPOSE_PROJECT_NAME)"
TLS_DIR="$(hostenv OPENBAO_TLS_DIR)"
CID="$(docker ps -q --filter "label=com.docker.compose.project=${PROJECT}" \
  --filter label=com.docker.compose.service=openbao | head -n 1)"
[ -n "$CID" ] || { echo "openbao: the ${PROJECT} openbao container is not running" >&2; exit 2; }
IMAGE="$(docker inspect --format '{{.Config.Image}}' "$CID")"
NET="${PROJECT}_secrets"

FAILS=0
bad() { echo "FAIL $*"; FAILS=$((FAILS + 1)); }
ok() { echo "ok   $*"; }

st="$(docker exec "$CID" bao status -format=json 2>/dev/null || true)"
if [ "$(jq -r '"\(.initialized) \(.sealed)"' <<<"$st" 2>/dev/null)" = "true false" ]; then
  ok "initialised and unsealed"
else
  bad "not initialised and unsealed: $(jq -c '{initialized, sealed}' <<<"$st" 2>/dev/null || echo 'no answer')"
fi

if [ -n "$(docker port "$CID" 2>/dev/null)" ]; then bad "the openbao container publishes: $(docker port "$CID" | tr '\n' ' ')"
else ok "no published port"; fi

if docker run --rm -e BAO_ADDR=https://openbao.internal:8200 -e BAO_CLIENT_TIMEOUT=5s "$IMAGE" status >/dev/null 2>&1; then
  bad "8200 answered a container on the default network"
else
  ok "8200 refused from the default network"
fi

client() { # <ca file> <bao args>: from the secrets network
  local ca="$1"; shift
  docker run --rm --network "$NET" --read-only -v "$ca:/ca.crt:ro" \
    -e BAO_ADDR=https://openbao.internal:8200 -e BAO_CACERT=/ca.crt -e BAO_CLIENT_TIMEOUT=5s "$IMAGE" "$@"
}
if client "$TLS_DIR/ca.crt" read -format=json sys/health sealedcode=200 uninitcode=200 >/dev/null 2>&1; then
  ok "TLS for openbao.internal from the secrets network"
else
  bad "the secrets network cannot reach openbao.internal over TLS with the stack's CA"
fi
other="$(mktemp)"
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -keyout /dev/null -out "$other" \
  -days 1 -subj /CN=untrusted 2>/dev/null
chmod 0644 "$other"
if client "$other" status >/dev/null 2>&1; then bad "a client trusting another CA connected"
else ok "a client trusting another CA is refused"; fi
rm -f "$other"

echo "${FAILS} failure(s)"
[ "$FAILS" -eq 0 ]
