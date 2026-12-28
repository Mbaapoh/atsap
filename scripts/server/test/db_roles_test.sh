#!/usr/bin/env bash
# K tier, and task 1.3's I tier on a throwaway database (prod-readiness
# design D3, D13; D-101): set-db-roles.sh against throwaway Postgres
# containers built from deploy/postgres/init, as on the server.
#
#   scripts/server/test/db_roles_test.sh
#
# Needs Docker and the postgres:16-alpine image the server compose uses.
# Creates and removes its own containers and network, publishes no port and
# never touches another database: role passwords are cluster-wide, so this
# must never run against a shared Postgres (the rig's, a scratch DB's).
set -euo pipefail
export LC_ALL=C
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
STAGE="$ROOT/scripts/server/set-db-roles.sh"
IMAGE="${POSTGRES_IMAGE:-postgres:16-alpine}"
# shellcheck source=scripts/server/test/lib.sh
. "$HERE/lib.sh"

ID="atsapbx-k-roles-$$"
W="$(mktemp -d)"
cleanup() {
  docker rm -f "$ID-legacy" "$ID-fresh" "$ID-bare" "$ID-client" >/dev/null 2>&1 || true
  docker network rm "$ID-net" >/dev/null 2>&1 || true
  rm -rf "$W"
}
trap cleanup EXIT

ROLES=(asterisk_engine atsapbx_app atsap_outbox_worker asterisk)
declare -A FILE=([asterisk_engine]=engine_db_password [atsapbx_app]=app_db_password
  [atsap_outbox_worker]=worker_db_password [asterisk]=postgres_password)
declare -A DB=([asterisk_engine]=atsapbx [atsapbx_app]=atsapbx [atsap_outbox_worker]=atsapbx [asterisk]=postgres)

new_secret() { (umask 077; openssl rand -base64 32 | tr '+/' '-_' | tr -d '=\n' > "$1"); }
install -d -m 0700 "$W/secrets"
for r in "${ROLES[@]}"; do new_secret "$W/secrets/${FILE[$r]}"; done
for f in ari_password ami_password; do new_secret "$W/secrets/$f"; done

# The bundle's init scripts as-is (a stack created before 1.3), and as
# deploy.sh scrubs them before a first start.
cp -R "$ROOT/deploy/postgres/init" "$W/init-legacy"
cp -R "$ROOT/deploy/postgres/init" "$W/init-scrubbed"
sed -i "s/ PASSWORD 'devpassword123'/ PASSWORD NULL/" "$W"/init-scrubbed/*.sql
chmod -R a+rX "$W/init-legacy" "$W/init-scrubbed"

docker network create "$ID-net" >/dev/null
start_pg() { # name init-dir-or-empty
  local mount=()
  [ -z "$2" ] || mount=(-v "$2:/docker-entrypoint-initdb.d:ro")
  docker run -d --name "$1" --network "$ID-net" -e POSTGRES_DB=asterisk -e POSTGRES_USER=asterisk \
    -e POSTGRES_PASSWORD=devpassword123 "${mount[@]}" "$IMAGE" postgres -c log_statement=all >/dev/null
}
docker run -d --name "$ID-client" --network "$ID-net" --entrypoint sleep "$IMAGE" infinity >/dev/null

# login <container> <role> <password>: a password login from another
# container on the network, as the app and Asterisk connect.
login() {
  printf '%s\n' "$3" | docker exec -i -e PGCONNECT_TIMEOUT=5 "$ID-client" sh -c '
    IFS= read -r PGPASSWORD; export PGPASSWORD
    exec psql -X -w -At -h "$1" -U "$2" -d "$3" -c "select 1"' sh "$1" "$2" "${DB[$2]}" >/dev/null 2>&1
}
secret_of() { cat "$W/secrets/${FILE[$1]}"; }
stage() { local c="$1"; shift; bash "$STAGE" --container "$c" --secrets "$W/secrets" --superuser asterisk "$@"; }
wait_tcp() {
  local _
  for _ in $(seq 1 120); do docker exec "$1" pg_isready -q -h 127.0.0.1 >/dev/null 2>&1 && return 0; sleep 1; done
  return 1
}

# The legacy stack: dev passwords and some data, as on staging today.
start_pg "$ID-legacy" "$W/init-legacy"
wait_tcp "$ID-legacy" || { docker logs "$ID-legacy" >&2; exit 1; }
docker exec -i "$ID-legacy" psql -X -q -v ON_ERROR_STOP=1 -U atsapbx_app -d atsapbx >/dev/null <<'SQL'
CREATE TABLE k_tenant (name text);
INSERT INTO k_tenant VALUES ('acme');
SQL

legacy_accepts_dev_password_before() {
  local r
  for r in "${ROLES[@]}"; do login "$ID-legacy" "$r" devpassword123 || fail "$r refused the dev password before the stage"; done
}

legacy_migrated_in_place() {
  stage "$ID-legacy" > "$T/out"
  assert_eq "$(grep -c 'password set from secrets' "$T/out")" 4 "four roles set"
  local r
  for r in "${ROLES[@]}"; do
    login "$ID-legacy" "$r" "$(secret_of "$r")" || fail "$r refuses its secret"
    ! login "$ID-legacy" "$r" devpassword123 || fail "$r still accepts the dev password"
  done
  assert_eq "$(docker exec "$ID-legacy" psql -X -At -U asterisk -d atsapbx -c 'select name from k_tenant')" acme "data kept"
}

rerun_changes_nothing() {
  local before after
  before="$(docker exec "$ID-legacy" psql -X -At -U asterisk -d postgres -c \
    "select string_agg(rolname || rolpassword, ',' order by rolname) from pg_authid")"
  stage "$ID-legacy" > "$T/out"
  assert_eq "$(grep -c ': unchanged' "$T/out")" 4 "four roles unchanged"
  after="$(docker exec "$ID-legacy" psql -X -At -U asterisk -d postgres -c \
    "select string_agg(rolname || rolpassword, ',' order by rolname) from pg_authid")"
  assert_eq "$after" "$before" "password hashes untouched on a re-run"
}

rotated_secret_takes_over() {
  local old; old="$(secret_of asterisk_engine)"
  new_secret "$W/secrets/engine_db_password"
  stage "$ID-legacy" > "$T/out"
  assert_contains "$T/out" 'role asterisk_engine: password set from secrets'
  login "$ID-legacy" asterisk_engine "$(secret_of asterisk_engine)" || fail "new secret refused"
  ! login "$ID-legacy" asterisk_engine "$old" || fail "old secret still accepted"
}

# The server logs every statement here (log_statement=all), so this also
# proves the stage turns statement logging off for its session (task 1.7).
no_secret_in_server_log() {
  docker logs "$ID-legacy" > "$T/log" 2>&1
  local r
  for r in "${ROLES[@]}"; do assert_not_contains "$T/log" "$(secret_of "$r")"; done
}

fresh_first_start_waits_for_init() {
  # The stage starts while the image's init scripts still run.
  start_pg "$ID-fresh" "$W/init-scrubbed"
  stage "$ID-fresh" > "$T/out"
  local r
  for r in "${ROLES[@]}"; do
    login "$ID-fresh" "$r" "$(secret_of "$r")" || fail "$r refuses its secret"
    ! login "$ID-fresh" "$r" devpassword123 || fail "$r accepts the dev password"
  done
}

refuses_missing_roles() {
  start_pg "$ID-bare" ""
  if stage "$ID-bare" 2>"$T/err" >/dev/null; then fail "stage succeeded without the roles"; fi
  assert_contains "$T/err" 'roles missing'
  assert_contains "$T/err" 'asterisk_engine'
}

refuses_malformed_secret() {
  cp -a "$W/secrets" "$T/secrets"
  echo devpassword123devpassword123devpassword123 > "$T/secrets/app_db_password"
  if bash "$STAGE" --container "$ID-legacy" --secrets "$T/secrets" --superuser asterisk 2>"$T/err" >/dev/null; then
    fail "stage accepted a development secret"
  fi
  assert_contains "$T/err" app_db_password
  login "$ID-legacy" atsapbx_app "$(secret_of atsapbx_app)" || fail "role changed on refusal"
}

# rotator_sql <container> <password> <sql>: runs sql as atsap_bao_rotator
# over the network, as OpenBao's database engine connects.
rotator_sql() {
  printf '%s\n' "$2" | docker exec -i -e PGCONNECT_TIMEOUT=5 "$ID-client" sh -c '
    IFS= read -r PGPASSWORD; export PGPASSWORD
    exec psql -X -w -At -v ON_ERROR_STOP=1 -h "$1" -U atsap_bao_rotator -d atsapbx -c "$2"' sh "$1" "$3"
}

# Task 2.6: OpenBao's login, created once with its first password, holding
# ADMIN OPTION on the two app roles only.
rotator_created_with_admin_on_app_roles_only() {
  new_secret "$W/secrets/bao_rotator_password"
  stage "$ID-legacy" > "$T/out"
  assert_contains "$T/out" 'role atsap_bao_rotator: created'
  local first; first="$(cat "$W/secrets/bao_rotator_password")"
  # What OpenBao's static role does: change an app role's password.
  rotator_sql "$ID-legacy" "$first" "ALTER ROLE atsapbx_app PASSWORD 'k-rotated-by-openbao-0123456789'" >/dev/null 2>&1 \
    || fail "the rotator cannot change atsapbx_app's password"
  login "$ID-legacy" atsapbx_app k-rotated-by-openbao-0123456789 || fail "rotated password refused"
  if rotator_sql "$ID-legacy" "$first" "ALTER ROLE asterisk_engine PASSWORD 'k-not-allowed-0123456789'" >/dev/null 2>&1; then
    fail "the rotator changed asterisk_engine's password"
  fi
  if rotator_sql "$ID-legacy" "$first" "ALTER ROLE asterisk PASSWORD 'k-not-allowed-0123456789'" >/dev/null 2>&1; then
    fail "the rotator changed the superuser's password"
  fi
  login "$ID-legacy" asterisk_engine "$(secret_of asterisk_engine)" || fail "asterisk_engine changed"
  # ADMIN without SET or INHERIT: it cannot act as the RLS-bypassing worker.
  if rotator_sql "$ID-legacy" "$first" "SET ROLE atsap_outbox_worker" >/dev/null 2>&1; then
    fail "the rotator can SET ROLE to the worker"
  fi
  docker logs "$ID-legacy" > "$T/log" 2>&1
  assert_not_contains "$T/log" "$first"
}

rotator_password_never_reset() {
  local first; first="$(cat "$W/secrets/bao_rotator_password")"
  new_secret "$W/secrets/bao_rotator_password" # as if KV held another value
  stage "$ID-legacy" --static-roles > "$T/out"
  assert_contains "$T/out" 'role atsap_bao_rotator: exists, password left to OpenBao'
  rotator_sql "$ID-legacy" "$first" "select 1" >/dev/null 2>&1 || fail "the rotator's password was reset"
}

# With --static-roles the app roles' passwords are OpenBao's: not set, not
# checked against files, which may be empty (the deploy's Agent renders
# them empty once a stack is switched).
static_roles_left_to_openbao() {
  : > "$W/secrets/app_db_password"; : > "$W/secrets/worker_db_password"
  stage "$ID-legacy" --static-roles > "$T/out"
  assert_contains "$T/out" 'passwords owned by OpenBao'
  assert_not_contains "$T/out" 'role atsapbx_app:'
  login "$ID-legacy" atsapbx_app k-rotated-by-openbao-0123456789 || fail "the stage reset atsapbx_app"
}

for t in legacy_accepts_dev_password_before legacy_migrated_in_place rerun_changes_nothing \
  rotated_secret_takes_over no_secret_in_server_log fresh_first_start_waits_for_init \
  refuses_missing_roles refuses_malformed_secret rotator_created_with_admin_on_app_roles_only \
  rotator_password_never_reset static_roles_left_to_openbao; do
  run_test "$t"
done
finish
