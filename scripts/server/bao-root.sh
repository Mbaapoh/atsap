# shellcheck shell=bash
# Sourced by the owner scripts that need a root token on the host
# (bao-migrate-secrets.sh, bao-db-static.sh). The caller sets CTR (the
# OpenBao container), ENV_NAME, KEY_FILE (staging's unseal key, or empty)
# and die(); then calls bao_root_acquire, which exports BAO_TOKEN, and
# revokes it at the end with bao_root_revoke unless --keep-root-token.
#
# The root token comes from BAO_TOKEN, or production's hidden prompt, or on
# staging one generated with the on-host unseal key (OQ-12b; the same
# ceremony as the runbook's, one share). Values travel through the
# environment of `docker exec` and its stdin, never a command line.

bao() {
  local env=(-e BAO_TOKEN)
  [ -z "${BAO_ADDR:-}" ] || env+=(-e BAO_ADDR)
  docker exec -i "${env[@]}" "$CTR" bao "$@"
}

# bao_require_unsealed: initialised and unsealed, or die.
bao_require_unsealed() {
  local status
  status="$(docker exec "$CTR" bao status -format=json 2>/dev/null || true)"
  [ "$(jq -r '.initialized // false' <<<"$status" 2>/dev/null)" = true ] || die "OpenBao is not initialised: run bao-init.sh first"
  [ "$(jq -r '.sealed' <<<"$status")" = false ] || die "OpenBao is sealed: unseal it first"
}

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

# bao_root_acquire: BAO_TOKEN set, exported and checked to be root.
bao_root_acquire() {
  local self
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
}

# bao_root_revoke: revokes BAO_TOKEN unless KEEP_ROOT=1 (tests).
bao_root_revoke() {
  if [ "${KEEP_ROOT:-0}" -eq 0 ] && [ -n "${BAO_TOKEN:-}" ]; then
    bao token revoke -self >/dev/null 2>&1 || echo "WARNING: could not revoke the root token" >&2
  fi
}
