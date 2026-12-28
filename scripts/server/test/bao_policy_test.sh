#!/usr/bin/env bash
# K tier for the OpenBao policies (prod-readiness task 2.0c, design D14.3,
# contract deploy/openbao/layout.md): every policy file is fmt-clean and
# has no glob, sudo, list or stray sys/ path; against a dev-mode OpenBao
# container each consumer's token reaches exactly the paths the contract
# table below names and is refused (403) everywhere else; the issuer mints
# secret_ids only response-wrapped with a short wrap TTL.
#
# Task 2.3 adds the bao-configure.sh tests (AppRoles, CIDR binding,
# wrapping, the issuer token file, root revocation, idempotency) and wires
# this file into `make ops-check`.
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
  # D-109: no policy may enable an auth method (go-jose v3 is reachable
  # only through the OIDC/JWT, Kubernetes and Okta methods).
  sys/auth sys/auth/approle sys/auth/oidc sys/auth/jwt sys/auth/kubernetes sys/auth/okta
)

bao_exec() { docker exec -i -e BAO_ADDR=http://127.0.0.1:8200 -e BAO_TOKEN="${TOKEN:-root}" "$BAO_CTR" bao "$@"; }

# configure [args]: bao-configure.sh against the dev server, the roles bound
# to CIDR (default: a network the test's requests never come from), the
# issuer token file in $T.
configure() {
  BAO_CONTAINER="$BAO_CTR" BAO_ADDR=http://127.0.0.1:8200 BAO_TOKEN="${CFG_TOKEN:-root}" \
    BAO_SECRETS_CIDR="${CIDR:-10.255.0.0/24}" BAO_ISSUER_TOKEN_FILE="$T/issuer.token" \
    scripts/server/bao-configure.sh "$@"
}

# login <role> <secret_id>: an AppRole login from inside the container
# (source 127.0.0.1); prints the answer, fails as the CLI does.
login() {
  local rid
  rid="$(TOKEN=root bao_exec read -field=role_id "auth/approle/role/$1/role-id")"
  TOKEN=root bao_exec write -format=json auth/approle/login role_id="$rid" secret_id="$2"
}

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

# D-109's compensating control, read statically too.
test_no_policy_names_sys_auth() {
  local bad
  bad="$(grep -n 'sys/auth' "$POLICIES"/*.hcl || true)"
  [ -z "$bad" ] || fail "a policy names sys/auth: $bad"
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

# bao-configure.sh creates the six AppRoles, each bound to its own policy
# alone, token TTL 1 h renewable to 24 h, secret_ids and tokens bound to
# the secrets network, secret_id TTL 7 days (deploy: 15 min, one use); a
# second run leaves everything as the first did.
test_configure_creates_approles() {
  [ -x scripts/server/bao-configure.sh ] || fail "scripts/server/bao-configure.sh missing (task 2.3)"
  configure --keep-root-token >/dev/null
  local r ttl uses
  for r in app deploy rotate backup coturn alerting; do
    assert_eq "$(TOKEN=root bao_exec read -field=token_policies "auth/approle/role/$r")" "[$r]" "$r policies"
    assert_eq "$(TOKEN=root bao_exec read -field=token_ttl "auth/approle/role/$r")" 3600 "$r token_ttl"
    assert_eq "$(TOKEN=root bao_exec read -field=token_max_ttl "auth/approle/role/$r")" 86400 "$r token_max_ttl"
    assert_eq "$(TOKEN=root bao_exec read -field=secret_id_bound_cidrs "auth/approle/role/$r")" "[10.255.0.0/24]" "$r secret_id cidrs"
    assert_eq "$(TOKEN=root bao_exec read -field=token_bound_cidrs "auth/approle/role/$r")" "[10.255.0.0/24]" "$r token cidrs"
    ttl=604800 uses=0
    [ "$r" != deploy ] || { ttl=900; uses=1; }
    assert_eq "$(TOKEN=root bao_exec read -field=secret_id_ttl "auth/approle/role/$r")" "$ttl" "$r secret_id_ttl"
    assert_eq "$(TOKEN=root bao_exec read -field=secret_id_num_uses "auth/approle/role/$r")" "$uses" "$r secret_id_num_uses"
    TOKEN=root bao_exec read -format=json "auth/approle/role/$r" | jq -S .data > "$T/first-$r"
  done
  # Idempotent: a second run converges to the same roles and engines.
  TOKEN=root bao_exec secrets list -format=json | jq -S 'map_values(.type)' > "$T/mounts-1"
  configure --keep-root-token >/dev/null
  for r in app deploy rotate backup coturn alerting; do
    TOKEN=root bao_exec read -format=json "auth/approle/role/$r" | jq -S .data > "$T/second-$r"
    diff -u "$T/first-$r" "$T/second-$r" || fail "$r changed on a second run"
  done
  TOKEN=root bao_exec secrets list -format=json | jq -S 'map_values(.type)' > "$T/mounts-2"
  diff -u "$T/mounts-1" "$T/mounts-2" || fail "mounts changed on a second run"
  assert_eq "$(jq -r '."atsapbx/", ."database/", ."transit/"' "$T/mounts-2" | tr '\n' ' ')" "kv database transit " "engines"
  assert_eq "$(TOKEN=root bao_exec auth list -format=json | jq -r 'keys | join(",")')" "approle/,token/" "auth methods"
  local key
  key="$(TOKEN=root bao_exec read -format=json transit/keys/atsapbx-storage-kek)"
  assert_eq "$(jq -r '.data | "\(.type) \(.exportable) \(.allow_plaintext_backup) \(.deletion_allowed)"' <<<"$key")" \
    "aes256-gcm96 false false false" "Transit KEK settings"
}

# The issuer token file is 0600, holds a token carrying the issuer policy
# only (and default), and mints wrapped secret_ids; a re-run keeps it.
test_configure_writes_issuer_token() {
  configure --keep-root-token >/dev/null
  assert_eq "$(mode_of "$T/issuer.token")" 600 "issuer.token mode"
  local tok
  tok="$(cat "$T/issuer.token")"
  assert_eq "$(TOKEN=$tok bao_exec token lookup -format=json | jq -r '.data.policies | join(",")')" default,issuer "issuer policies"
  assert_eq "$(TOKEN=$tok bao_exec token lookup -format=json | jq -r '.data.period')" 259200 "issuer period"
  TOKEN=$tok bao_exec write -wrap-ttl=120s -field=wrapping_token -f auth/approle/role/deploy/secret-id >/dev/null \
    || fail "the issuer token cannot mint a wrapped secret_id"
  configure --keep-root-token >/dev/null
  assert_eq "$(cat "$T/issuer.token")" "$tok" "a valid issuer token is kept"
}

# A secret_id used from outside the secrets network is refused; the same
# login from inside the bound CIDR works.
test_secret_id_from_outside_cidr_refused() {
  configure --keep-root-token >/dev/null
  local sid out
  sid="$(TOKEN=root bao_exec write -field=secret_id -f auth/approle/role/app/secret-id)"
  if out="$(login app "$sid" 2>&1)"; then fail "login from 127.0.0.1 outside 10.255.0.0/24 accepted"; fi
  grep -qiE 'cidr|unauthorized|permission denied' <<<"$out" || fail "unexpected refusal: $out"
  CIDR=127.0.0.1/32 configure --keep-root-token >/dev/null
  sid="$(TOKEN=root bao_exec write -field=secret_id -f auth/approle/role/app/secret-id)"
  login app "$sid" | jq -e '.auth.client_token != null' >/dev/null || fail "login from inside the bound CIDR refused"
  configure --keep-root-token >/dev/null # back to the default binding
}

# A wrapped secret_id unwraps once; a second unwrap is refused.
test_wrapped_secret_id_second_unwrap_refused() {
  configure --keep-root-token >/dev/null
  local issuer wrap out
  issuer="$(cat "$T/issuer.token")"
  wrap="$(TOKEN=$issuer bao_exec write -wrap-ttl=120s -field=wrapping_token -f auth/approle/role/app/secret-id)"
  TOKEN=$wrap bao_exec unwrap -field=secret_id >/dev/null || fail "first unwrap refused"
  if out="$(TOKEN=$wrap bao_exec unwrap -field=secret_id 2>&1)"; then fail "second unwrap accepted"; fi
}

# A wrapping token past its TTL is refused.
test_expired_wrap_refused() {
  configure --keep-root-token >/dev/null
  local issuer wrap
  issuer="$(cat "$T/issuer.token")"
  wrap="$(TOKEN=$issuer bao_exec write -wrap-ttl=1s -field=wrapping_token -f auth/approle/role/app/secret-id)"
  sleep 3
  if TOKEN=$wrap bao_exec unwrap -field=secret_id >/dev/null 2>&1; then fail "an expired wrapping token unwrapped"; fi
}

# Without --keep-root-token the root token it ran with no longer works.
test_configure_revokes_its_root_token() {
  local child
  child="$(TOKEN=root bao_exec token create -policy=root -field=token)"
  CFG_TOKEN="$child" configure > "$T/out" || { cat "$T/out" >&2; fail "configure failed"; }
  assert_contains "$T/out" "root token revoked"
  if TOKEN=$child bao_exec token lookup >/dev/null 2>&1; then fail "the root token still works"; fi
  ! grep -qF "$child" "$T/out" || fail "configure printed the root token"
  ! grep -qF "$(cat "$T/issuer.token")" "$T/out" || fail "configure printed the issuer token"
}

# A non-root token is refused before anything changes.
test_configure_refuses_non_root_token() {
  local app
  app="$(token_for app)"
  if CFG_TOKEN="$app" configure --keep-root-token > "$T/out" 2>&1; then fail "configured with a non-root token"; fi
  assert_contains "$T/out" "not a root token"
}

run_test test_policy_set_is_exactly_the_consumers
run_test test_no_glob_in_any_path
run_test test_no_sudo_list_or_stray_sys
run_test test_no_policy_names_sys_auth
docker info >/dev/null 2>&1 || { echo "Docker is not available"; exit 1; }
run_test test_fmt_leaves_every_file_unchanged
trap stop_server EXIT
start_server
run_test test_each_consumer_reaches_exactly_its_paths
run_test test_live_reads_allowed_and_refused
run_test test_issuer_mints_only_wrapped_secret_ids
run_test test_configure_creates_approles
run_test test_configure_writes_issuer_token
run_test test_secret_id_from_outside_cidr_refused
run_test test_wrapped_secret_id_second_unwrap_refused
run_test test_expired_wrap_refused
run_test test_configure_refuses_non_root_token
run_test test_configure_revokes_its_root_token
finish
