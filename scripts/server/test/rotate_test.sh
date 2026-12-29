#!/usr/bin/env bash
# K tier (prod-readiness task 1.6, design D3, D13): rotate-engine-secrets.sh
# on a stack directory laid out as the deploy bundle lays it out, against a
# throwaway Postgres built from deploy/postgres/init and a stand-in engine.
#
#   scripts/server/test/rotate_test.sh
#
# Needs Docker and the postgres:16-alpine image the server compose uses.
# The stand-in engine is a busybox container on the test network under the
# alias `asterisk`: it serves ARI (8088) and AMI (5038) logins checked
# against the ari.conf/manager.conf it last "loaded" (at start, or on
# `asterisk -rx "module reload res_ari.so"` / `"manager reload"`), so a
# rotation passes only if it re-renders and reloads before it checks. A
# `docker` shim on PATH answers the compose-label lookups and `docker
# compose` (the app restart), records every argument list, and passes
# everything else (exec, restart) to the real Docker; a `curl` shim answers
# /readyz. Creates and removes its own containers and network, publishes no
# port and never touches another database (role passwords are
# cluster-wide).
set -euo pipefail
export LC_ALL=C
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
IMAGE="${POSTGRES_IMAGE:-postgres:16-alpine}"
# shellcheck source=scripts/server/test/lib.sh
. "$HERE/lib.sh"

ID="atsapbx-k-rotate-$$"
W="$(mktemp -d)"
cleanup() {
  docker rm -f "$ID-pg" "$ID-ast" "$ID-client" >/dev/null 2>&1 || true
  docker network rm "$ID-net" >/dev/null 2>&1 || true
  rm -rf "$W"
}
trap cleanup EXIT

ROTATED=(ari_password ami_password engine_db_password app_db_password worker_db_password)
declare -A ROLE_FILE=([asterisk_engine]=engine_db_password [atsapbx_app]=app_db_password
  [atsap_outbox_worker]=worker_db_password [asterisk]=postgres_password)
declare -A ROLE_DB=([asterisk_engine]=atsapbx [atsapbx_app]=atsapbx [atsap_outbox_worker]=atsapbx [asterisk]=postgres)
TAG=0123456789abcdef0123456789abcdef01234567

# --- The stand-in engine -------------------------------------------------
mkdir -p "$W/fake" "$W/stacks"
cat > "$W/fake/load" <<'EOF'
#!/bin/sh
# load ari|ami: what Asterisk does on a reload, from the bind-mounted files.
conf="/stacks/$(cat /stacks/active)/engine-conf"
mkdir -p /state
case "$1" in
  ari) sed -n 's/^password = //p' "$conf/ari.conf" > /state/ari ;;
  ami) sed -n 's/^secret = //p' "$conf/manager.conf" > /state/ami ;;
esac
EOF
cat > "$W/fake/asterisk" <<'EOF'
#!/bin/sh
# asterisk -rx "<command>"; /stacks/reload-broken makes reloads not take.
mkdir -p /state
echo "$2" >> /state/log
broken=0; [ -e /stacks/reload-broken ] && broken=1
case "$2" in
  "module reload res_ari.so") [ "$broken" = 1 ] || /fake/load ari ;;
  "manager reload") [ "$broken" = 1 ] || /fake/load ami ;;
  "module reload res_pgsql.so" | "core waitfullybooted") ;;
  *) exit 1 ;;
esac
EOF
cat > "$W/fake/ari" <<'EOF'
#!/bin/sh
auth=""
while IFS= read -r line; do
  line="$(printf '%s' "$line" | tr -d '\r')"
  [ -z "$line" ] && break
  case "$line" in "Authorization: Basic "*) auth="${line#Authorization: Basic }" ;; esac
done
want="$(printf 'voipapp:%s' "$(cat /state/ari)" | base64 | tr -d '\n')"
if [ -n "$auth" ] && [ "$auth" = "$want" ]; then printf 'HTTP/1.1 200 OK\r\n\r\n{}'; else printf 'HTTP/1.1 401 Unauthorized\r\n\r\n'; fi
EOF
cat > "$W/fake/ami" <<'EOF'
#!/bin/sh
printf 'Asterisk Call Manager/9.0.0\r\n'
secret="" logoff=""
while IFS= read -r line; do
  line="$(printf '%s' "$line" | tr -d '\r')"
  case "$line" in
    "Secret: "*) secret="${line#Secret: }" ;;
    "Action: Logoff") logoff=1 ;;
    "")
      if [ -n "$logoff" ]; then printf 'Response: Goodbye\r\n\r\n'; exit 0; fi
      if [ -n "$secret" ]; then
        if [ "$secret" = "$(cat /state/ami)" ]; then printf 'Response: Success\r\nMessage: Authentication accepted\r\n\r\n'
        else printf 'Response: Error\r\nMessage: Authentication failed\r\n\r\n'; fi
        secret=""
      fi ;;
  esac
done
EOF
cat > "$W/fake/start" <<'EOF'
#!/bin/sh
/fake/load ari; /fake/load ami
nc -lk -p 8088 -e /fake/ari &
nc -lk -p 5038 -e /fake/ami &
wait
EOF
chmod 0755 "$W"/fake/*
chmod 0755 "$W/stacks"

# --- Shims ---------------------------------------------------------------
REAL_DOCKER="$(command -v docker)"
mkdir -p "$W/bin"
cat > "$W/bin/docker" <<'EOF'
#!/usr/bin/env bash
printf 'docker %s\n' "$*" >> "$SHIM_LOG"
case "${1:-}" in
  compose)
    [ ! -e "$SHIM_DIR/compose-fails" ] || { echo "compose up failed (test)" >&2; exit 1; }
    echo "compose-up IMAGE_TAG=${IMAGE_TAG:-}" >> "$SHIM_LOG"; exit 0 ;;
  ps)
    case "$*" in *"label=com.docker.compose.project=$SHIM_PROJECT "*) ;; *) exit 0 ;; esac
    case "$*" in
      *service=postgres*) echo "$SHIM_PG" ;;
      *service=asterisk*) echo "$SHIM_AST" ;;
      *service=app*) echo fake-app ;;
    esac
    exit 0 ;;
  inspect)
    if [ "${*: -1}" = fake-app ]; then echo "ghcr.io/mbaapoh/atsap-api:$SHIM_TAG"; exit 0; fi ;;
esac
exec "$REAL_DOCKER" "$@"
EOF
cat > "$W/bin/curl" <<'EOF'
#!/usr/bin/env bash
printf 'curl %s\n' "$*" >> "$SHIM_LOG"
[ ! -e "$SHIM_DIR/not-ready" ]
EOF
chmod 0755 "$W/bin/docker" "$W/bin/curl"
export REAL_DOCKER SHIM_LOG="$W/shim.log" SHIM_DIR="$W" SHIM_PG="$ID-pg" SHIM_AST="$ID-ast" SHIM_TAG="$TAG"
: > "$SHIM_LOG"

# --- Containers ----------------------------------------------------------
cp -R "$ROOT/deploy/postgres/init" "$W/init"
chmod -R a+rX "$W/init"
docker network create "$ID-net" >/dev/null
docker run -d --name "$ID-pg" --network "$ID-net" -e POSTGRES_DB=asterisk -e POSTGRES_USER=asterisk \
  -e POSTGRES_PASSWORD=devpassword123 -v "$W/init:/docker-entrypoint-initdb.d:ro" "$IMAGE" \
  postgres -c log_statement=all >/dev/null
docker run -d --name "$ID-client" --network "$ID-net" --entrypoint sleep "$IMAGE" infinity >/dev/null

# --- Stacks, as the bundle and a first deploy leave them -----------------
# deploy_stack <env>: the bundle's files, host.env from the bootstrap (with
# this directory as STACK_DIR), a .env, then what deploy.sh does before the
# app starts: secrets, engine-conf, .env credentials, role passwords.
deploy_stack() {
  local env="$1" s="$W/stacks/$1"
  mkdir -p "$s/conf.prod"
  cp "$ROOT"/scripts/server/{rotate-engine-secrets,render-engine-conf,render-app-env,set-db-roles}.sh "$s/"
  cp "$ROOT/deploy/docker-compose.server.yml" "$ROOT/deploy/docker-compose.openbao.yml" "$s/"
  cp "$ROOT"/core/conf.prod/*.conf.tmpl "$s/conf.prod/"
  # host.env where the bootstrap puts it (root's /etc/atsapbx/<env>, task 1.7).
  mkdir -p "$W/etc/$env"
  bash "$ROOT/scripts/server/bootstrap.sh" --env "$env" --print-host-env | sed "s|^STACK_DIR=.*|STACK_DIR=$s|" > "$W/etc/$env/host.env"
  { cat "$HERE/fixtures/app.env"; echo "ATSAPBX_JWT_KEY=k-tier-jwt-key"; } > "$s/.env"
  bash "$s/render-engine-conf.sh" --templates "$s/conf.prod" --secrets "$s/secrets" --out "$s/engine-conf" \
    --env-file "$s/.env" --env-file "$W/etc/$env/host.env" >/dev/null
  bash "$s/render-app-env.sh" --secrets "$s/secrets" --env-file "$s/.env" >/dev/null
  bash "$s/set-db-roles.sh" --container "$ID-pg" --secrets "$s/secrets" --superuser asterisk >/dev/null
}
# use_stack <env>: the stand-in engine and the shim serve this stack.
use_stack() {
  S="$W/stacks/$1"
  echo "$1" > "$W/stacks/active"
  SHIM_PROJECT="$(sed -n 's/^COMPOSE_PROJECT_NAME=//p' "$W/etc/$1/host.env")"
  export S SHIM_PROJECT
  docker exec "$ID-ast" /fake/load ari
  docker exec "$ID-ast" /fake/load ami
}

export ATSAPBX_ETC_DIR="$W/etc"
deploy_stack staging
deploy_stack production
docker run -d --name "$ID-ast" --network "$ID-net" --network-alias asterisk --entrypoint /fake/start \
  -v "$W/fake:/fake:ro" -v "$W/fake/asterisk:/usr/local/bin/asterisk:ro" -v "$W/stacks:/stacks:ro" \
  "$IMAGE" >/dev/null
use_stack staging

# --- Helpers -------------------------------------------------------------
export PATH="$W/bin:$PATH"
rotate() { bash "$S/rotate-engine-secrets.sh" "$@"; }

# login <role> <secret value>: a password login from another container, as
# the app and Asterisk connect.
login() {
  printf '%s\n' "$2" | docker exec -i -e PGCONNECT_TIMEOUT=5 "$ID-client" sh -c '
    IFS= read -r PGPASSWORD; export PGPASSWORD
    exec psql -X -w -At -h "$1" -U "$2" -d "$3" -c "select 1"' sh "$ID-pg" "$1" "${ROLE_DB[$1]}" >/dev/null 2>&1
}
# engine_accepts ari|ami <value>: the stand-in engine's loaded value.
engine_loaded() { docker exec "$ID-ast" cat "/state/$1"; }
snapshot() { # every secret value of the stack, one per line
  local f
  for f in "${ROTATED[@]}" postgres_password; do printf '%s=%s\n' "$f" "$(cat "$S/secrets/$f")"; done
}
value_of() { sed -n "s/^$1=//p" "$2"; }
state_hash() {
  { snapshot; cat "$S/.env" "$S"/engine-conf/*; \
    docker exec "$ID-pg" psql -X -At -U asterisk -d postgres -c \
      "select string_agg(rolname || rolpassword, ',' order by rolname) from pg_authid"; } | sha256sum
}

# assert_rotated <old snapshot> <run output>: every rotated value changed,
# its files rewritten 0600, the old values refused and the new accepted,
# the superuser untouched, and no value printed or put on a command line.
assert_rotated() {
  local old="$1" out="$2" f role new
  snapshot > "$T/new"
  assert_eq "$(mode_of "$S/secrets")" 700 "secrets dir mode"
  for f in "${ROTATED[@]}"; do
    [ "$(value_of "$f" "$old")" != "$(value_of "$f" "$T/new")" ] || fail "$f not rotated"
    assert_eq "$(mode_of "$S/secrets/$f")" 600 "$f mode"
  done
  assert_eq "$(value_of postgres_password "$T/new")" "$(value_of postgres_password "$old")" "superuser secret kept"
  assert_eq "$(mode_of "$S/.env")" 600 ".env mode"
  grep -qx "ARI_PASSWORD=$(value_of ari_password "$T/new")" "$S/.env" || fail ".env ARI_PASSWORD not the new value"
  grep -qx "AMI_PASSWORD=$(value_of ami_password "$T/new")" "$S/.env" || fail ".env AMI_PASSWORD not the new value"
  grep -q "^DATABASE_URL=postgres://atsapbx_app:$(value_of app_db_password "$T/new")@" "$S/.env" || fail ".env DATABASE_URL"
  grep -q "^DATABASE_WORKER_URL=postgres://atsap_outbox_worker:$(value_of worker_db_password "$T/new")@" "$S/.env" \
    || fail ".env DATABASE_WORKER_URL"
  assert_contains "$S/.env" "ATSAPBX_JWT_KEY=k-tier-jwt-key"
  # The app's env file follows, still without the superuser's settings.
  grep -q "^DATABASE_URL=postgres://atsapbx_app:$(value_of app_db_password "$T/new")@" "$S/app.env" || fail "app.env DATABASE_URL"
  assert_eq "$(grep -c '^POSTGRES_' "$S/app.env" || true)" 0 "POSTGRES_ keys in app.env"
  assert_contains "$S/engine-conf/ari.conf" "password = $(value_of ari_password "$T/new")"
  assert_contains "$S/engine-conf/manager.conf" "secret = $(value_of ami_password "$T/new")"
  assert_contains "$S/engine-conf/res_pgsql.conf" "dbpass = $(value_of engine_db_password "$T/new")"
  assert_eq "$(engine_loaded ari)" "$(value_of ari_password "$T/new")" "engine reloaded ARI"
  assert_eq "$(engine_loaded ami)" "$(value_of ami_password "$T/new")" "engine reloaded AMI"
  for role in asterisk_engine atsapbx_app atsap_outbox_worker asterisk; do
    f="${ROLE_FILE[$role]}"
    new="$(value_of "$f" "$T/new")"
    login "$role" "$new" || fail "$role refuses its new value"
    if [ "$role" != asterisk ]; then ! login "$role" "$(value_of "$f" "$old")" || fail "$role accepts its old value"; fi
  done
  [ ! -e "$S/secrets/.rotation" ] || fail "pending rotation left behind"
  grep -q "compose-up IMAGE_TAG=$TAG" "$SHIM_LOG" || fail "app not recreated on the running tag"
  grep -q "^docker compose -p ${SHIM_PROJECT} .* up -d --no-deps .*app$" "$SHIM_LOG" || fail "no app recreate for ${SHIM_PROJECT}"
  grep -q "^curl .*/readyz" "$SHIM_LOG" || fail "readiness not checked"
  for f in "${ROTATED[@]}" postgres_password; do
    for v in "$(value_of "$f" "$old")" "$(value_of "$f" "$T/new")"; do
      assert_not_contains "$out" "$v"
      assert_not_contains "$SHIM_LOG" "$v"
    done
  done
  assert_contains "$out" "rotated 5 secrets"
}

# --- Tests ---------------------------------------------------------------
staging_rotation() {
  snapshot > "$T/old"; : > "$SHIM_LOG"
  rotate --env staging > "$T/out" 2>&1 || { cat "$T/out" >&2; fail "rotation failed"; }
  assert_rotated "$T/old" "$T/out"
  docker exec "$ID-ast" cat /state/log > "$T/cli"
  assert_contains "$T/cli" "module reload res_pgsql.so"
  assert_contains "$T/cli" "manager reload"
  assert_contains "$T/cli" "module reload res_ari.so"
}

rerun_rotates_again() {
  snapshot > "$T/old"; : > "$SHIM_LOG"
  rotate --env staging > "$T/out" 2>&1 || { cat "$T/out" >&2; fail "second rotation failed"; }
  assert_rotated "$T/old" "$T/out"
}

dry_run_changes_nothing() {
  local before; before="$(state_hash)"; : > "$SHIM_LOG"
  rotate --env staging --dry-run > "$T/out" 2>&1 || { cat "$T/out" >&2; fail "dry run failed"; }
  assert_contains "$T/out" "dry run: nothing changed"
  assert_contains "$T/out" "ari_password ami_password engine_db_password app_db_password worker_db_password"
  assert_eq "$(state_hash)" "$before" "state after a dry run"
  ! grep -q -e '^docker compose' -e '^curl' "$SHIM_LOG" || fail "dry run restarted or probed the app"
  [ ! -e "$S/secrets/.rotation" ] || fail "dry run left a pending rotation"
}

interrupted_rotation_resumes() {
  snapshot > "$T/old"; : > "$SHIM_LOG"
  touch "$W/compose-fails"
  if rotate --env staging > "$T/out1" 2>&1; then rm -f "$W/compose-fails"; fail "rotation succeeded with compose failing"; fi
  rm -f "$W/compose-fails"
  [ -d "$S/secrets/.rotation" ] || fail "no pending rotation after the failure"
  snapshot > "$T/mid"
  rotate --env staging --dry-run > "$T/dry" 2>&1
  assert_contains "$T/dry" "reuse the pending values"
  rotate --env staging > "$T/out2" 2>&1 || { cat "$T/out2" >&2; fail "resume failed"; }
  assert_contains "$T/out2" "an interrupted rotation is pending"
  snapshot > "$T/after"
  assert_eq "$(cat "$T/after")" "$(cat "$T/mid")" "the resumed run kept the interrupted run's values"
  cat "$T/out1" "$T/out2" > "$T/out"
  assert_rotated "$T/old" "$T/out"
}

reload_not_taken_restarts_engine() {
  snapshot > "$T/old"; : > "$SHIM_LOG"
  touch "$W/stacks/reload-broken"
  rotate --env staging > "$T/out" 2>&1 || { rm -f "$W/stacks/reload-broken"; cat "$T/out" >&2; fail "rotation failed"; }
  rm -f "$W/stacks/reload-broken"
  assert_contains "$T/out" "restarting it"
  grep -q "^docker restart $ID-ast" "$SHIM_LOG" || fail "engine not restarted"
  assert_rotated "$T/old" "$T/out"
}

refuses_wrong_env() {
  local before; before="$(state_hash)"
  if rotate --env production > /dev/null 2> "$T/err"; then fail "rotated a staging stack as production"; fi
  assert_contains "$T/err" "refused: --env production"
  assert_eq "$(state_hash)" "$before" "state after a refusal"
}

refuses_while_locked() {
  local before; before="$(state_hash)"
  if flock "$S/.stack.lock" bash "$S/rotate-engine-secrets.sh" --env staging > /dev/null 2> "$T/err"; then
    fail "rotated while the stack lock was held"
  fi
  assert_contains "$T/err" ".stack.lock"
  assert_eq "$(state_hash)" "$before" "state after a refusal"
}

# Task 2.10 (D-110): with OpenBao off the rotation leaves out the OpenBao
# overlay, needs no docker-compose.openbao.yml, and still rotates.
rotation_with_openbao_off() {
  local h="$W/etc/staging/host.env"
  sed -i 's/^OPENBAO=on$/OPENBAO=off/' "$h"
  mv "$S/docker-compose.openbao.yml" "$T/overlay"
  snapshot > "$T/old"; : > "$SHIM_LOG"
  rotate --env staging > "$T/out" 2>&1 || { cat "$T/out" >&2; mv "$T/overlay" "$S/docker-compose.openbao.yml"; sed -i 's/^OPENBAO=off$/OPENBAO=on/' "$h"; fail "rotation failed"; }
  mv "$T/overlay" "$S/docker-compose.openbao.yml"; sed -i 's/^OPENBAO=off$/OPENBAO=on/' "$h"
  assert_rotated "$T/old" "$T/out"
  assert_eq "$(grep '^docker compose' "$SHIM_LOG" | grep -c openbao || true)" 0 "OpenBao in a compose call (off)"
}

production_rotation() {
  use_stack production
  snapshot > "$T/old"; : > "$SHIM_LOG"
  rotate --env production > "$T/out" 2>&1 || { cat "$T/out" >&2; fail "production rotation failed"; }
  assert_rotated "$T/old" "$T/out"
  assert_contains "$T/out" "production: rotating engine secrets of atsapbx-prod"
}

no_secret_in_server_log() {
  docker logs "$ID-pg" > "$T/log" 2>&1
  local s f
  for s in staging production; do
    for f in "${ROTATED[@]}"; do assert_not_contains "$T/log" "$(cat "$W/stacks/$s/secrets/$f")"; done
  done
}

for t in staging_rotation rerun_rotates_again dry_run_changes_nothing interrupted_rotation_resumes \
  reload_not_taken_restarts_engine refuses_wrong_env refuses_while_locked rotation_with_openbao_off production_rotation \
  no_secret_in_server_log; do
  run_test "$t"
done
finish
