#!/usr/bin/env bash
# The deploy's privileged stage (prod-readiness task 1.3, design D3; D-101):
# sets the database roles' passwords from the stack's host secrets, as the
# Postgres superuser inside the postgres container, before the app and
# Asterisk start. Runs on the host from deploy.sh:
#
#   set-db-roles.sh --container <postgres container> --secrets secrets \
#     --superuser <POSTGRES_USER>
#
# Roles and the secret file each takes (render-engine-conf.sh generates the
# files):
#   asterisk_engine      engine_db_password   (res_pgsql realtime)
#   atsapbx_app          app_db_password      (DATABASE_URL)
#   atsap_outbox_worker  worker_db_password   (DATABASE_WORKER_URL)
#   <superuser>          postgres_password    (cdr_pgsql, cel_pgsql)
#
# --static-roles (task 2.6): OpenBao's database engine owns atsapbx_app's
# and atsap_outbox_worker's passwords (static roles); this stage then
# neither sets nor checks them, beyond refusing the development password.
#
# atsap_bao_rotator (task 2.6, design D14.4), OpenBao's own login: when
# bao_rotator_password is non-empty and the role does not exist, it is
# created (LOGIN CREATEROLE, nothing else) with that first password. An
# existing role's password is never touched: OpenBao rotates it
# (rotate-root) and no person knows it. Whenever the role exists, it holds
# ADMIN OPTION on the two app roles, and on nothing else.
#
# deploy/postgres/init creates the first three with a development password
# (deploy.sh scrubs it to PASSWORD NULL on the host before a first start).
# For each role: if the secret already authenticates over the network,
# nothing changes; otherwise `ALTER ROLE ... PASSWORD` runs over the
# container's local socket (trusted, so a superuser password change never
# locks this stage out). Then every role must authenticate with its secret
# and must refuse the development password. Idempotent: a re-run with the
# same secrets changes nothing. Secrets never appear on a command line or
# in the server log: they travel on stdin, and the session turns
# log_statement off (a server with log_statement=all would log the ALTER)
# and raises log_min_error_statement so a failing statement is not logged.
set -euo pipefail

DEV_PASSWORD=devpassword123
die() { echo "set-db-roles: $*" >&2; exit 1; }

CONTAINER="" SECRETS="" SUPERUSER="" STATIC=0 TIMEOUT="${SET_DB_ROLES_TIMEOUT:-180}"
ROTATOR=atsap_bao_rotator
while [ $# -gt 0 ]; do
  case "$1" in
    --container) CONTAINER="${2:?}"; shift 2 ;;
    --secrets) SECRETS="${2:?}"; shift 2 ;;
    --superuser) SUPERUSER="${2:?}"; shift 2 ;;
    --static-roles) STATIC=1; shift ;;
    *) die "unknown argument: $1" ;;
  esac
done
[ -n "$CONTAINER" ] && [ -n "$SECRETS" ] && [ -n "$SUPERUSER" ] \
  || die "usage: --container NAME --secrets DIR --superuser NAME"
[[ "$SUPERUSER" =~ ^[a-z_][a-z0-9_]{0,62}$ ]] || die "invalid superuser name"

# role secret-file database (the database the role's client connects to).
ROLES=("asterisk_engine engine_db_password atsapbx")
APP_ROLES=(atsapbx_app atsap_outbox_worker)
if [ "$STATIC" -eq 0 ]; then
  ROLES+=("atsapbx_app app_db_password atsapbx" "atsap_outbox_worker worker_db_password atsapbx")
fi
ROLES+=("${SUPERUSER} postgres_password postgres")

secret() {
  local file="$SECRETS/$1" v
  [ -f "$file" ] || die "secret $1 missing in $SECRETS (render-engine-conf.sh creates it)"
  v="$(cat "$file")"
  [ "${#v}" -ge 32 ] && [[ "$v" =~ ^[A-Za-z0-9_-]+$ ]] || die "secret $1 is malformed"
  case "$v" in *devpassword*) die "secret $1 is a development default" ;; esac
  printf '%s' "$v"
}

# Read every secret before touching the database.
declare -A PW
for entry in "${ROLES[@]}"; do
  read -r role file _ <<<"$entry"
  PW[$role]="$(secret "$file")"
done

# Wait until the server accepts TCP: during a first start the image's init
# scripts run on a socket-only temporary server, and the roles do not exist
# until they finish.
ready=0
for _ in $(seq 1 "$TIMEOUT"); do
  if docker exec "$CONTAINER" pg_isready -q -h 127.0.0.1 -p 5432 >/dev/null 2>&1; then ready=1; break; fi
  sleep 1
done
[ "$ready" -eq 1 ] || die "postgres in ${CONTAINER} did not accept connections within ${TIMEOUT}s"

# su_sql: runs stdin as the superuser over the local socket.
su_sql() { docker exec -i "$CONTAINER" psql -X -q -At -v ON_ERROR_STOP=1 -U "$SUPERUSER" -d postgres; }

# authenticates <role> <database> <password>: a password login over the
# container's own network address (pg_hba's scram-sha-256 line; loopback
# and the socket are trusted, so they would prove nothing).
authenticates() {
  printf '%s\n' "$3" | docker exec -i -e PGCONNECT_TIMEOUT=5 "$CONTAINER" sh -c '
    IFS= read -r PGPASSWORD; export PGPASSWORD
    addr="$(hostname -i | tr " " "\n" | grep -v "^127\." | head -n 1)"
    [ -n "$addr" ] || exit 3
    exec psql -X -w -At -h "$addr" -U "$1" -d "$2" -c "select 1"' sh "$1" "$2" >/dev/null 2>&1
}

role_exists() { [ "$(printf "select 1 from pg_roles where rolname = '%s';\n" "$1" | su_sql)" = 1 ]; }
missing=""
for entry in "${ROLES[@]}"; do
  read -r role _ <<<"$entry"
  role_exists "$role" || missing+=" $role"
done
for role in "${APP_ROLES[@]}"; do role_exists "$role" || missing+=" $role"; done
[ -z "$missing" ] || die "roles missing in the database:${missing}"

for entry in "${ROLES[@]}"; do
  read -r role _ db <<<"$entry"
  if authenticates "$role" "$db" "${PW[$role]}"; then
    echo "role ${role}: unchanged"
    continue
  fi
  printf "SET log_statement = 'none';\nSET log_min_error_statement = panic;\nALTER ROLE \"%s\" PASSWORD '%s';\n" "$role" "${PW[$role]}" | su_sql \
    || die "ALTER ROLE ${role} failed"
  echo "role ${role}: password set from secrets"
done

for entry in "${ROLES[@]}"; do
  read -r role _ db <<<"$entry"
  authenticates "$role" "$db" "${PW[$role]}" || die "role ${role} does not authenticate with its secret"
  ! authenticates "$role" "$db" "$DEV_PASSWORD" || die "role ${role} still accepts the development password"
done
echo "database roles verified: ${#ROLES[@]} authenticate with their secrets only"
if [ "$STATIC" -eq 1 ]; then
  for role in "${APP_ROLES[@]}"; do
    ! authenticates "$role" atsapbx "$DEV_PASSWORD" || die "role ${role} still accepts the development password"
  done
  echo "roles ${APP_ROLES[*]}: passwords owned by OpenBao (static roles), not set here"
fi

# OpenBao's login (see the header).
ROTATOR_PW=""
[ ! -s "$SECRETS/bao_rotator_password" ] || ROTATOR_PW="$(secret bao_rotator_password)"
if ! role_exists "$ROTATOR" && [ -n "$ROTATOR_PW" ]; then
  printf "SET log_statement = 'none';\nSET log_min_error_statement = panic;\nCREATE ROLE %s LOGIN CREATEROLE NOSUPERUSER NOCREATEDB NOREPLICATION NOBYPASSRLS PASSWORD '%s';\n" \
    "$ROTATOR" "$ROTATOR_PW" | su_sql || die "CREATE ROLE ${ROTATOR} failed"
  authenticates "$ROTATOR" atsapbx "$ROTATOR_PW" || die "role ${ROTATOR} does not authenticate with its first password"
  echo "role ${ROTATOR}: created with its first password (bao-db-static.sh --enable hands it to OpenBao)"
elif role_exists "$ROTATOR"; then
  echo "role ${ROTATOR}: exists, password left to OpenBao"
fi
if role_exists "$ROTATOR"; then
  # ADMIN only: INHERIT FALSE and SET FALSE (PostgreSQL 16), so the rotator
  # can change the roles' passwords but never act as them (the worker
  # bypasses RLS).
  printf 'GRANT %s TO %s WITH ADMIN OPTION, INHERIT FALSE, SET FALSE;\n' "$(IFS=,; echo "${APP_ROLES[*]}")" "$ROTATOR" | su_sql 2>/dev/null \
    || die "GRANT to ${ROTATOR} failed"
  # Exactly those two memberships, with exactly those options.
  got="$(printf "select string_agg(r.rolname || ':' || m.admin_option || '/' || m.inherit_option || '/' || m.set_option, ',' order by r.rolname) from pg_auth_members m join pg_roles r on r.oid = m.roleid join pg_roles u on u.oid = m.member where u.rolname = '%s';\n" "$ROTATOR" | su_sql)"
  [ "$got" = "atsap_outbox_worker:true/false/false,atsapbx_app:true/false/false" ] || die "role ${ROTATOR} has unexpected memberships: ${got}"
  attrs="$(printf "select concat(rolsuper::int, rolcreaterole::int, rolcreatedb::int, rolreplication::int, rolbypassrls::int) from pg_roles where rolname = '%s';\n" "$ROTATOR" | su_sql)"
  [ "$attrs" = "01000" ] || die "role ${ROTATOR} has attributes beyond LOGIN CREATEROLE"
fi
