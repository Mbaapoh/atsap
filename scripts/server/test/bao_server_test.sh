#!/usr/bin/env bash
# K tier for the OpenBao server (prod-readiness tasks 2.2 and 2.3, design
# D14.1-D14.3, D-109): a throwaway server from our image
# (deploy/openbao/Dockerfile) on deploy/openbao/openbao.hcl, as the server
# compose runs it (read-only root, no capabilities, nonroot, the secrets
# network alias), with TLS material from bootstrap.sh --openbao-tls.
# Proves the config starts with TLS and both audit devices; the server is
# unreachable from another network; bao-init.sh refuses production
# without a terminal and runs staging's 1/1 init, unseal and configuration
# without printing a key or token; a restart seals and the key file
# unseals (what the openbao-unsealer sidecar does; its Go code has unit
# tests); bao-configure.sh is idempotent under a root token generated with
# the key and revokes it; no policy on the server grants sys/auth.
#
# Needs Docker and jq. OPENBAO_SERVER_IMAGE skips the build (an image
# built from deploy/openbao/Dockerfile).
set -euo pipefail
cd "$(dirname "$0")/../../.."
# shellcheck source=scripts/server/test/lib.sh
. scripts/server/test/lib.sh

docker info >/dev/null 2>&1 || { echo "Docker is not available"; exit 1; }
ID="atsapbx-bao-srv-test-$$"
IMAGE="${OPENBAO_SERVER_IMAGE:-$ID:image}"
W="$(mktemp -d)" # survives the tests: TLS material, key and issuer files
CTR="$ID" NET="$ID-net"

cleanup() {
  docker rm -f "$CTR" >/dev/null 2>&1 || true
  docker network rm "$NET" >/dev/null 2>&1 || true
  docker volume rm "$ID-data" "$ID-audit" >/dev/null 2>&1 || true
  [ -n "${OPENBAO_SERVER_IMAGE:-}" ] || docker rmi "$IMAGE" >/dev/null 2>&1 || true
  rm -rf "$W"
}
trap cleanup EXIT

[ -n "${OPENBAO_SERVER_IMAGE:-}" ] || docker build -q -t "$IMAGE" deploy/openbao >/dev/null
bash scripts/server/bootstrap.sh --env staging --openbao-tls "$W/ca" "$W/tls"
# As root the bootstrap makes the key root:65532 0440; here (no root) the
# test user owns it, so the server's uid reads it as "other".
chmod 0444 "$W/tls/server.key"
chmod 0755 "$W/tls"
mkdir -m 0700 "$W/unseal"
docker network create --internal "$NET" >/dev/null
SUBNET="$(docker network inspect "$NET" --format '{{(index .IPAM.Config 0).Subnet}}')"

start_server() {
  docker run -d --name "$CTR" --network "$NET" --network-alias openbao.internal \
    --read-only --cap-drop ALL --security-opt no-new-privileges:true \
    -e BAO_ADDR=https://127.0.0.1:8200 -e BAO_CACERT=/openbao/tls/ca.crt -e BAO_TLS_SERVER_NAME=openbao.internal \
    -v "$ID-data:/openbao/data" -v "$ID-audit:/openbao/audit" \
    -v "$PWD/deploy/openbao/openbao.hcl:/openbao/config/openbao.hcl:ro" -v "$W/tls:/openbao/tls:ro" \
    "$IMAGE" >/dev/null
  wait_api
}

# wait_api: until the API answers (sealed or not), as the compose
# healthcheck asks it.
wait_api() {
  local i
  for i in $(seq 1 60); do
    docker exec "$CTR" /usr/bin/bao read -format=json sys/health sealedcode=200 uninitcode=200 >/dev/null 2>&1 && return 0
    [ "$i" -lt 60 ] || { docker logs "$CTR" 2>&1 | tail -20; return 1; }
    sleep 1
  done
}

status() { docker exec "$CTR" bao status -format=json 2>/dev/null || true; }

# client <bao args>: the bao CLI in a container on the secrets network,
# trusting the stack's CA, addressing the server by its alias.
client() {
  docker run --rm -i --network "$NET" --read-only -v "$W/tls/ca.crt:/ca.crt:ro" \
    -e BAO_ADDR=https://openbao.internal:8200 -e BAO_CACERT=/ca.crt ${CLIENT_TOKEN:+-e BAO_TOKEN="$CLIENT_TOKEN"} \
    "$IMAGE" "$@"
}

init_staging() {
  BAO_CONTAINER="$CTR" BAO_UNSEAL_KEY_FILE="$W/unseal/unseal.key" BAO_SECRETS_CIDR="$SUBNET" \
    BAO_ISSUER_TOKEN_FILE="$W/issuer.token" bash scripts/server/bao-init.sh --env staging
}

# root_from_key: a root token generated with the unseal key (the runbook's
# ceremony, staging's 1 share).
root_from_key() {
  # The unauthenticated sys/generate-root/* endpoints (the CLI's
  # `operator generate-root` uses the authenticated generate-root-token/*).
  # The attempt, started without an OTP, returns one.
  local att otp nonce enc
  att="$(docker exec "$CTR" bao write -format=json -f sys/generate-root/attempt)"
  otp="$(jq -r .data.otp <<<"$att")" nonce="$(jq -r .data.nonce <<<"$att")"
  enc="$(tr -d '\n' < "$W/unseal/unseal.key" | docker exec -i "$CTR" bao write -format=json sys/generate-root/update \
    nonce="$nonce" key=- | jq -r .data.encoded_token)"
  xor_decode "$enc" "$otp"
}

# xor_decode <encoded token> <otp>: the root token, base64(token XOR otp)
# undone locally (the 2.7 CLI's -decode asks the authenticated endpoint).
xor_decode() {
  local b64="$1" enc otp out="" i
  while [ $(( ${#b64} % 4 )) -ne 0 ]; do b64+="="; done
  enc="$(printf '%s' "$b64" | base64 -d | od -An -v -tx1 | tr -d ' \n')"
  otp="$(printf '%s' "$2" | od -An -v -tx1 | tr -d ' \n')"
  for ((i = 0; i < ${#enc}; i += 2)); do
    printf -v out '%s\\x%02x' "$out" $(( 0x${enc:i:2} ^ 0x${otp:i:2} ))
  done
  printf '%b' "$out"
}

test_server_starts_with_tls_and_answers_uninitialised() {
  assert_eq "$(status | jq -r '"\(.initialized) \(.sealed) \(.storage_type)"')" "false true raft" "status"
  # Over TLS by name from the secrets network, with the stack's CA.
  assert_eq "$(client read -format=json sys/health sealedcode=200 uninitcode=200 | jq -r .data.initialized)" false "TLS by name"
  local out
  if out="$(docker run --rm --network "$NET" -e BAO_ADDR=http://openbao.internal:8200 "$IMAGE" status 2>&1)"; then
    fail "plain HTTP answered"
  fi
  grep -qiE 'http request to an https server' <<<"$out" || fail "plain HTTP: unexpected answer: $out"
  # A client that does not trust the internal CA is refused.
  if docker run --rm --network "$NET" -e BAO_ADDR=https://openbao.internal:8200 "$IMAGE" status >/dev/null 2>&1; then
    fail "a client without the internal CA connected"
  fi
}

test_unreachable_from_another_network() {
  local out
  if out="$(docker run --rm -e BAO_ADDR=https://openbao.internal:8200 -e BAO_CLIENT_TIMEOUT=5s "$IMAGE" status 2>&1)"; then
    fail "reached from the default network"
  fi
  grep -qiE 'no such host|lookup|dial|timeout' <<<"$out" || fail "unexpected answer from the default network: $out"
}

test_production_init_refuses_without_terminal() {
  if BAO_CONTAINER="$CTR" bash scripts/server/bao-init.sh --env production < /dev/null > "$T/out" 2>&1; then
    fail "production init ran without a terminal"
  fi
  assert_contains "$T/out" "terminal only"
  assert_eq "$(status | jq -r .initialized)" false "still uninitialised"
}

test_staging_init_unseals_configures_and_prints_no_secret() {
  init_staging > "$T/out" 2>&1 || { cat "$T/out" >&2; fail "bao-init.sh --env staging failed"; }
  assert_eq "$(status | jq -r '"\(.initialized) \(.sealed) \(.n) \(.t)"')" "true false 1 1" "status after init"
  assert_eq "$(mode_of "$W/unseal/unseal.key")" 400 "unseal key mode"
  assert_eq "$(mode_of "$W/issuer.token")" 600 "issuer token mode"
  ! grep -qF "$(cat "$W/unseal/unseal.key")" "$T/out" || fail "bao-init printed the unseal key"
  ! grep -qF "$(cat "$W/issuer.token")" "$T/out" || fail "bao-init printed the issuer token"
  ! grep -qE '(^|[^a-z])s\.[A-Za-z0-9]{20,}' "$T/out" || fail "bao-init printed something token-shaped"
  assert_contains "$T/out" "root token revoked"
  # Re-running changes nothing.
  init_staging > "$T/out2" 2>&1
  assert_contains "$T/out2" "already initialised"
}

test_audit_devices_write_hmac_only() {
  local log
  log="$(docker cp "$CTR:/openbao/audit/audit.log" - | tar -xO)"
  [ -n "$log" ] || fail "the file audit device wrote nothing"
  grep -q 'hmac-sha256:' <<<"$log" || fail "no HMAC'd value in the audit log"
  ! grep -qF "$(cat "$W/issuer.token")" <<<"$log" || fail "the issuer token is in the audit log in clear"
  [ "$(docker logs "$CTR" 2>/dev/null | grep -c '"type":"request"')" -gt 0 ] || fail "no stdout audit device entries"
}

test_issuer_and_cidr_bound_login() {
  local issuer wrap sid rid out
  issuer="$(cat "$W/issuer.token")"
  wrap="$(CLIENT_TOKEN="$issuer" client write -wrap-ttl=120s -field=wrapping_token -f auth/approle/role/app/secret-id)"
  sid="$(CLIENT_TOKEN="$wrap" client unwrap -field=secret_id)"
  # The role id is not secret; the issuer may read it.
  rid="$(CLIENT_TOKEN="$issuer" client read -field=role_id auth/approle/role/app/role-id)"
  # From the secrets network: accepted.
  client write -format=json auth/approle/login role_id="$rid" secret_id="$sid" | jq -e '.auth.client_token != null' >/dev/null \
    || fail "login from the secrets network refused"
  # From inside the server container (127.0.0.1, outside the subnet): refused.
  wrap="$(CLIENT_TOKEN="$issuer" client write -wrap-ttl=120s -field=wrapping_token -f auth/approle/role/app/secret-id)"
  sid="$(CLIENT_TOKEN="$wrap" client unwrap -field=secret_id)"
  if out="$(docker exec "$CTR" bao write auth/approle/login role_id="$rid" secret_id="$sid" 2>&1)"; then
    fail "login from outside the bound CIDR accepted"
  fi
}

test_restart_seals_and_the_key_file_unseals() {
  docker restart "$CTR" >/dev/null
  wait_api
  assert_eq "$(status | jq -r .sealed)" true "sealed after a restart"
  tr -d '\n' < "$W/unseal/unseal.key" | docker exec -i "$CTR" bao write -format=json sys/unseal key=- >/dev/null
  assert_eq "$(status | jq -r .sealed)" false "unsealed with the key file"
}

test_configure_idempotent_and_revokes_generated_root() {
  local root r p tok
  root="$(root_from_key)"
  [ -n "$root" ] || fail "no root token generated"
  BAO_TOKEN="$root" BAO_CONTAINER="$CTR" BAO_SECRETS_CIDR="$SUBNET" BAO_ISSUER_TOKEN_FILE="$W/issuer.token" \
    bash scripts/server/bao-configure.sh --keep-root-token > "$T/c1" 2>&1 || { cat "$T/c1" >&2; fail "configure 1"; }
  for r in app deploy rotate backup coturn alerting; do
    CLIENT_TOKEN="$root" client read -format=json "auth/approle/role/$r" | jq -S .data > "$T/a-$r"
  done
  assert_contains "$T/c1" "kept the valid issuer token"
  # D-109: only token and approle; no policy on the server grants sys/auth.
  assert_eq "$(CLIENT_TOKEN="$root" client auth list -format=json | jq -r 'keys | join(",")')" "approle/,token/" "auth methods"
  for p in $(CLIENT_TOKEN="$root" client policy list -format=json | jq -r '.[] | select(. != "root")'); do
    tok="$(CLIENT_TOKEN="$root" client token create -policy="$p" -field=token)"
    assert_eq "$(CLIENT_TOKEN="$root" client write -format=json sys/capabilities token="$tok" \
      paths=sys/auth,sys/auth/oidc,sys/auth/jwt,sys/auth/kubernetes,sys/auth/okta,sys/auth/approle \
      | jq -r '[.data | to_entries[] | select(.key != "capabilities") | .value | join(",")] | unique | join(" ")')" \
      deny "policy $p on sys/auth"
  done
  BAO_TOKEN="$root" BAO_CONTAINER="$CTR" BAO_SECRETS_CIDR="$SUBNET" BAO_ISSUER_TOKEN_FILE="$W/issuer.token" \
    bash scripts/server/bao-configure.sh > "$T/c2" 2>&1 || { cat "$T/c2" >&2; fail "configure 2"; }
  assert_contains "$T/c2" "root token revoked"
  if CLIENT_TOKEN="$root" client token lookup >/dev/null 2>&1; then fail "the generated root token still works"; fi
  # The second run left the roles as the first did (read with a fresh root).
  root="$(root_from_key)"
  for r in app deploy rotate backup coturn alerting; do
    CLIENT_TOKEN="$root" client read -format=json "auth/approle/role/$r" | jq -S .data > "$T/b-$r"
    diff -u "$T/a-$r" "$T/b-$r" || fail "$r changed on the second run"
  done
  CLIENT_TOKEN="$root" client token revoke -self >/dev/null
}

start_server
run_test test_server_starts_with_tls_and_answers_uninitialised
run_test test_unreachable_from_another_network
run_test test_production_init_refuses_without_terminal
run_test test_staging_init_unseals_configures_and_prints_no_secret
run_test test_audit_devices_write_hmac_only
run_test test_issuer_and_cidr_bound_login
run_test test_restart_seals_and_the_key_file_unseals
run_test test_configure_idempotent_and_revokes_generated_root
finish
