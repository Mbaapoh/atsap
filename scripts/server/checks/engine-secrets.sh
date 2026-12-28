#!/usr/bin/env bash
# Slice-1 gate: the engine accepts the current secrets and refuses the dev
# value (prod-readiness task 1.7; runbook docs/runbooks/rotate-secrets.md).
# Run on the host as the stack's deploy user (reads secrets/, 0600) or root:
#
#   sudo -u deploy bash scripts/server/checks/engine-secrets.sh --env staging
#
# From inside the postgres container (on the stack network; ARI and AMI are
# not published) it checks ARI (HTTP 200 with the secret, 401 with the dev
# value), AMI login (accepted, refused with the dev value), and a password
# login for asterisk_engine, atsapbx_app and atsap_outbox_worker (accepted;
# refused with the dev value). Secrets travel on stdin only, never argv, and
# are never printed. Exit 1 on any failure.
set -euo pipefail
USAGE="usage: engine-secrets.sh --env staging|production"
[ "${1:-}" = --env ] && [ "$#" -eq 2 ] || { echo "$USAGE" >&2; exit 2; }
case "$2" in staging | production) ;; *) echo "$USAGE" >&2; exit 2 ;; esac
HOST_ENV="${ATSAPBX_ETC_DIR:-/etc/atsapbx}/$2/host.env"
[ -f "$HOST_ENV" ] || { echo "engine-secrets: ${HOST_ENV} missing" >&2; exit 2; }
hostenv() { awk -v k="$1" 'index($0, k "=") == 1 { v = substr($0, length(k) + 2) } END { print v }' "$HOST_ENV"; }
STACK_DIR="$(hostenv STACK_DIR)"
PROJECT="$(hostenv COMPOSE_PROJECT_NAME)"
SECRETS="$STACK_DIR/secrets"
DEV="devpassword"   # the dev value the checks must see refused
PG_CID="$(docker ps -q --filter "label=com.docker.compose.project=${PROJECT}" \
  --filter "label=com.docker.compose.service=postgres" | head -n 1)"
[ -n "$PG_CID" ] || { echo "engine-secrets: the ${PROJECT} postgres container is not running" >&2; exit 2; }

FAILS=0
bad() { echo "FAIL $*"; FAILS=$((FAILS + 1)); }
ok() { echo "ok   $*"; }

# ari_status <secret on stdin>: first HTTP status line's code.
ari_status() {
  { printf 'voipapp:%s' "$(cat)" | base64 | tr -d '\n'; echo; } | docker exec -i "$PG_CID" sh -c '
    IFS= read -r cred
    printf "GET /ari/asterisk/info HTTP/1.0\r\nHost: asterisk\r\nAuthorization: Basic %s\r\n\r\n" "$cred" \
      | nc -w 5 asterisk 8088 | head -n 1' 2>/dev/null | awk '{ print $2 }' || true
}
ami_ok() { # secret on stdin
  local out
  out="$( { cat; echo; } | docker exec -i "$PG_CID" sh -c '
    IFS= read -r secret
    printf "Action: Login\r\nUsername: voipapp\r\nSecret: %s\r\nEvents: off\r\n\r\nAction: Logoff\r\n\r\n" "$secret" \
      | nc -w 5 asterisk 5038' 2>/dev/null || true)"
  grep -q 'Authentication accepted' <<<"$out"
}
db_ok() { # db_ok <role> <db>, secret on stdin
  { cat; echo; } | docker exec -i -e PGCONNECT_TIMEOUT=5 "$PG_CID" sh -c '
    IFS= read -r PGPASSWORD; export PGPASSWORD
    addr="$(hostname -i | tr " " "\n" | grep -v "^127\." | head -n 1)"
    [ -n "$addr" ] || exit 3
    exec psql -X -w -At -h "$addr" -U "$1" -d "$2" -c "select 1"' sh "$1" "$2" >/dev/null 2>&1
}

if [ "$(ari_status < "$SECRETS/ari_password")" = 200 ]; then ok "ARI accepts the current secret"; else bad "ARI refuses the current secret"; fi
if [ "$(printf %s "$DEV" | ari_status)" = 401 ]; then ok "ARI refuses the dev value"; else bad "ARI does not answer 401 to the dev value"; fi
if ami_ok < "$SECRETS/ami_password"; then ok "AMI accepts the current secret"; else bad "AMI refuses the current secret"; fi
if printf %s "$DEV" | ami_ok; then bad "AMI accepts the dev value"; else ok "AMI refuses the dev value"; fi
for entry in "asterisk_engine engine_db_password" "atsapbx_app app_db_password" "atsap_outbox_worker worker_db_password"; do
  read -r role file <<<"$entry"
  if db_ok "$role" atsapbx < "$SECRETS/$file"; then ok "role ${role} accepts its secret"; else bad "role ${role} refuses its secret"; fi
  if printf %s "$DEV" | db_ok "$role" atsapbx; then bad "role ${role} accepts the dev value"; else ok "role ${role} refuses the dev value"; fi
done

[ "$FAILS" -eq 0 ] || { echo "engine-secrets: ${FAILS} failure(s)" >&2; exit 1; }
echo "engine-secrets: ok"
