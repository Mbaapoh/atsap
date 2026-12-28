#!/usr/bin/env bash
# K tier for the OpenBao policies (prod-readiness task 2.0c, design D14.3,
# contract deploy/openbao/layout.md): every policy file is fmt-clean and
# has no glob, sudo, list or stray sys/ path; against a dev-mode OpenBao
# container each consumer's token reaches exactly the paths the contract
# table below names and is refused (403) everywhere else; the issuer mints
# secret_ids only response-wrapped with a short wrap TTL.
#
# The last test, test_configure_creates_approles, stays red until task
# 2.3 adds scripts/server/bao-configure.sh; 2.3 wires this file into
# `make ops-check` once it is green.
#
# Needs Docker and jq. OPENBAO_IMAGE overrides the image (default: the digest
# under vetting in docs/TOOLSET.md).
set -euo pipefail
cd "$(dirname "$0")/../../.."
# shellcheck source=scripts/server/test/lib.sh
. scripts/server/test/lib.sh

POLICIES=deploy/openbao/policies
CONSUMERS=(app deploy rotate backup issuer coturn alerting)
IMAGE="${OPENBAO_IMAGE:-quay.io/openbao/openbao@sha256:6e7c059d654591ae0bc342e9d86d7f8e8c63ecc3353d1b7ea9087da302969908}"
BAO_CTR="atsapbx-bao-policy-test-$$"

# The contract: consumer, path, capabilities (as `bao token capabilities`
# prints them). Any (consumer, path) pair in UNIVERSE not listed is deny.
EXPECTED="$(cat <<'EOF'
app atsapbx/data/app/jwt read
app atsapbx/data/app/smtp read
app atsapbx/data/app/google_oidc read
app atsapbx/data/app/licence read
app atsapbx/data/app/media_signing read
app atsapbx/data/app/database read
app atsapbx/data/engine/ari read
app atsapbx/data/engine/ami read
app atsapbx/data/coturn/turn read
app database/static-creds/app read
app database/static-creds/worker read
app transit/encrypt/atsapbx-storage-kek update
app transit/decrypt/atsapbx-storage-kek update
app transit/rewrap/atsapbx-storage-kek update
app transit/keys/atsapbx-storage-kek read
deploy atsapbx/data/engine/ari read
deploy atsapbx/data/engine/ami read
deploy atsapbx/data/engine/asterisk_engine read
deploy atsapbx/data/coturn/turn read
deploy atsapbx/data/alerting/smtp read
deploy atsapbx/data/deploy/postgres read
deploy atsapbx/data/app/database read
rotate atsapbx/data/engine/ari create, read, update
rotate atsapbx/data/engine/ami create, read, update
rotate atsapbx/data/engine/asterisk_engine create, read, update
backup atsapbx/data/backup/repository read
backup sys/storage/raft/snapshot read
coturn atsapbx/data/coturn/turn read
alerting atsapbx/data/alerting/smtp read
EOF
)"
for r in app deploy rotate backup coturn alerting; do
  EXPECTED+=$'\n'"issuer auth/approle/role/$r/secret-id update"
  EXPECTED+=$'\n'"issuer auth/approle/role/$r/secret-id-accessor/destroy update"
  EXPECTED+=$'\n'"issuer auth/approle/role/$r/role-id read"
done

# Every path above plus the ones no consumer may touch.
mapfile -t UNIVERSE < <(printf '%s\n' "$EXPECTED" | awk '{print $2}' | sort -u)
UNIVERSE+=(
  atsapbx/data/ atsapbx/data/app atsapbx/data/app/other atsapbx/metadata/app/jwt
  atsapbx/metadata/ atsapbx/delete/app/jwt atsapbx/destroy/deploy/postgres
  atsapbx/data/engine/other atsapbx/data/deploy/other
  database/static-creds/other database/rotate-role/app database/rotate-root/atsapbx
  database/config/atsapbx database/creds/app
  transit/keys/atsapbx-storage-kek/rotate transit/keys/atsapbx-storage-kek/config
  transit/export/encryption-key/atsapbx-storage-kek transit/backup/atsapbx-storage-kek
  transit/encrypt/other transit/keys/other
  auth/approle/login auth/approle/role/app auth/approle/role/other/secret-id
  auth/approle/role/app/secret-id/lookup auth/token/create
  sys/policies/acl/app sys/mounts/atsapbx sys/storage/raft/snapshot-force
  sys/seal sys/audit sys/raw/core
)

bao_exec() { docker exec -i -e BAO_ADDR=http://127.0.0.1:8200 -e BAO_TOKEN="${TOKEN:-root}" "$BAO_CTR" bao "$@"; }

start_server() {
  docker run -d --name "$BAO_CTR" --entrypoint bao "$IMAGE" \
    server -dev -dev-root-token-id=root >/dev/null 2>&1
  local i
  for i in $(seq 1 60); do
    bao_exec status >/dev/null 2>&1 && break
    [ "$i" -lt 60 ] || { docker logs "$BAO_CTR" | tail -20; echo "dev server did not start"; return 1; }
    sleep 1
  done
  for c in "${CONSUMERS[@]}"; do bao_exec policy write "$c" - < "$POLICIES/$c.hcl" >/dev/null; done
}

stop_server() { docker rm -f "$BAO_CTR" >/dev/null 2>&1 || true; }

# token_for <consumer>: a token carrying that policy (and default, as an
# AppRole login token does).
token_for() { TOKEN=root bao_exec token create -policy="$1" -field=token; }

test_policy_set_is_exactly_the_consumers() {
  local got want
  got="$(cd "$POLICIES" && ls)"
  want="$(printf '%s.hcl\n' "${CONSUMERS[@]}" | sort)"
  assert_eq "$got" "$want" "policy files"
}

test_no_glob_in_any_path() {
  local bad
  bad="$(grep -nE '^[[:space:]]*path[[:space:]]+"[^"]*[*+][^"]*"' "$POLICIES"/*.hcl || true)"
  [ -z "$bad" ] || fail "glob in a policy path: $bad"
}

test_no_sudo_list_or_stray_sys() {
  local bad
  bad="$(grep -nE '"(sudo|list|deny)"' "$POLICIES"/*.hcl || true)"
  [ -z "$bad" ] || fail "sudo, list or explicit deny: $bad"
  bad="$(grep -nE 'path[[:space:]]+"sys/' "$POLICIES"/*.hcl | grep -v '^deploy/openbao/policies/backup.hcl:.*"sys/storage/raft/snapshot"' || true)"
  [ -z "$bad" ] || fail "sys/ path outside the backup's snapshot: $bad"
}

test_fmt_leaves_every_file_unchanged() {
  cp "$POLICIES"/*.hcl "$T/"
  chmod -R a+rwX "$T"
  docker run --rm --user "$(id -u)" -v "$T:/p" -w /p --entrypoint sh "$IMAGE" \
    -c 'for f in *.hcl; do bao policy fmt "$f" >/dev/null || exit 1; done' 2>&1 | grep -v '^WARNING' || true
  diff -ru "$POLICIES" "$T" || fail "bao policy fmt changes a policy file"
}

test_each_consumer_reaches_exactly_its_paths() {
  local c tok p want paths got_file="$T/got" want_file="$T/want"
  : > "$got_file"; : > "$want_file"
  paths="$(IFS=,; echo "${UNIVERSE[*]}")"
  for c in "${CONSUMERS[@]}"; do
    tok="$(token_for "$c")"
    # One sys/capabilities call per consumer for every path.
    TOKEN=root bao_exec write -format=json sys/capabilities token="$tok" paths="$paths" \
      | jq -r --arg c "$c" '.data | to_entries[] | select(.key != "capabilities") | "\($c) \(.key) \(.value | join(", "))"' >> "$got_file"
    for p in "${UNIVERSE[@]}"; do
      want="$(printf '%s\n' "$EXPECTED" | awk -v c="$c" -v p="$p" '$1 == c && $2 == p { $1 = ""; $2 = ""; sub(/^  /, ""); print }')"
      echo "$c $p ${want:-deny}" >> "$want_file"
    done
  done
  sort -o "$got_file" "$got_file"; sort -o "$want_file" "$want_file"
  diff -u "$want_file" "$got_file" || fail "capabilities differ from the contract"
}

# Live requests: the allowed read answers, the denied one is a 403.
test_live_reads_allowed_and_refused() {
  TOKEN=root bao_exec secrets enable -path=atsapbx kv-v2 >/dev/null 2>&1 || true
  TOKEN=root bao_exec secrets enable transit >/dev/null 2>&1 || true
  TOKEN=root bao_exec write -f transit/keys/atsapbx-storage-kek type=aes256-gcm96 >/dev/null
  TOKEN=root bao_exec kv put atsapbx/app/jwt private_key=jwt-test-value >/dev/null
  TOKEN=root bao_exec kv put atsapbx/deploy/postgres password=super-test-value >/dev/null
  TOKEN=root bao_exec kv put atsapbx/engine/ari password=ari-test-value >/dev/null

  local app deploy rotate coturn out
  app="$(token_for app)"; deploy="$(token_for deploy)"; rotate="$(token_for rotate)"; coturn="$(token_for coturn)"
  [ "$(TOKEN=$app bao_exec kv get -field=private_key atsapbx/app/jwt)" = jwt-test-value ] || fail "app cannot read app/jwt"
  out="$(TOKEN=$app bao_exec kv get atsapbx/deploy/postgres 2>&1 || true)"
  grep -q 'Code: 403' <<<"$out" || fail "app read deploy/postgres: $out"
  [ "$(TOKEN=$deploy bao_exec kv get -field=password atsapbx/deploy/postgres)" = super-test-value ] || fail "deploy cannot read deploy/postgres"
  out="$(TOKEN=$deploy bao_exec kv get atsapbx/app/jwt 2>&1 || true)"
  grep -q 'Code: 403' <<<"$out" || fail "deploy read app/jwt: $out"
  TOKEN=$rotate bao_exec kv put atsapbx/engine/ari password=ari-rotated >/dev/null || fail "rotate cannot write engine/ari"
  out="$(TOKEN=$rotate bao_exec kv put atsapbx/app/jwt private_key=x 2>&1 || true)"
  grep -q 'Code: 403' <<<"$out" || fail "rotate wrote app/jwt: $out"
  out="$(TOKEN=$coturn bao_exec kv get atsapbx/engine/ari 2>&1 || true)"
  grep -q 'Code: 403' <<<"$out" || fail "coturn read engine/ari: $out"
  TOKEN=$app bao_exec write -field=ciphertext transit/encrypt/atsapbx-storage-kek plaintext=AAAA >/dev/null \
    || fail "app cannot encrypt with the KEK"
  out="$(TOKEN=$app bao_exec write -f transit/keys/atsapbx-storage-kek/rotate 2>&1 || true)"
  grep -q 'Code: 403' <<<"$out" || fail "app rotated the KEK: $out"
}

test_issuer_mints_only_wrapped_secret_ids() {
  TOKEN=root bao_exec auth enable approle >/dev/null 2>&1 || true
  TOKEN=root bao_exec write auth/approle/role/app token_policies=app >/dev/null
  local issuer out
  issuer="$(token_for issuer)"
  out="$(TOKEN=$issuer bao_exec write -f auth/approle/role/app/secret-id 2>&1 || true)"
  grep -q 'Code: 403' <<<"$out" || fail "issuer minted an unwrapped secret_id: $out"
  out="$(TOKEN=$issuer bao_exec write -wrap-ttl=300s -f auth/approle/role/app/secret-id 2>&1 || true)"
  grep -q 'Code: 403' <<<"$out" || fail "issuer minted a secret_id wrapped for 300 s: $out"
  TOKEN=$issuer bao_exec write -wrap-ttl=120s -field=wrapping_token -f auth/approle/role/app/secret-id >/dev/null \
    || fail "issuer cannot mint a wrapped secret_id"
}

# Red until task 2.3: bao-configure.sh creates the six AppRoles, each
# bound to its own policy alone, token TTL 1 h renewable to 24 h.
test_configure_creates_approles() {
  [ -x scripts/server/bao-configure.sh ] || fail "scripts/server/bao-configure.sh missing (task 2.3)"
  BAO_CONTAINER="$BAO_CTR" BAO_TOKEN=root scripts/server/bao-configure.sh >/dev/null
  local r
  for r in app deploy rotate backup coturn alerting; do
    assert_eq "$(TOKEN=root bao_exec read -field=token_policies "auth/approle/role/$r")" "[$r]" "$r policies"
    assert_eq "$(TOKEN=root bao_exec read -field=token_ttl "auth/approle/role/$r")" 3600 "$r token_ttl"
    assert_eq "$(TOKEN=root bao_exec read -field=token_max_ttl "auth/approle/role/$r")" 86400 "$r token_max_ttl"
  done
}

run_test test_policy_set_is_exactly_the_consumers
run_test test_no_glob_in_any_path
run_test test_no_sudo_list_or_stray_sys
docker info >/dev/null 2>&1 || { echo "Docker is not available"; exit 1; }
run_test test_fmt_leaves_every_file_unchanged
trap stop_server EXIT
start_server
run_test test_each_consumer_reaches_exactly_its_paths
run_test test_live_reads_allowed_and_refused
run_test test_issuer_mints_only_wrapped_secret_ids
run_test test_configure_creates_approles
finish
