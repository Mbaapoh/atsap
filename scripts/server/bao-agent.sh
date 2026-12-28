#!/usr/bin/env bash
# The deploy's side of the OpenBao Agents (prod-readiness tasks 2.4 and 2.5,
# design D14.5). Runs on the host as the stack's deploy user, from the
# stack directory the deploy bundle installs it in, with the issuer token
# bao-configure.sh left in <stack>/openbao/issuer.token:
#
#   bao-agent.sh app-secret-id --env E
#     A fresh secret_id for the app's Agent (AppRole `app`): minted
#     response-wrapped with the issuer token (wrap TTL 60 s), the wrapping
#     token checked to come from the app role's secret-id path (a wrapping
#     token from anywhere else is refused), unwrapped here, and written with
#     the role id to <run>/app-agent/ (0640, the deploy user's group, which
#     the Agent container gets through group_add). The previous secret_id is
#     destroyed by accessor once the new one is in place; the running Agent
#     keeps its token and logs in with the new file on its next login. Run by
#     every deploy and by bootstrap.sh's daily timer (the secret_id lives 7
#     days), and at boot (<run> is a tmpfs).
#
#   bao-agent.sh render-deploy --env E
#     The deploy's one-shot Agent (AppRole `deploy`, deploy/openbao/agent/
#     deploy.hcl): a wrapped secret_id (one use, 15 minutes) and the role id
#     in <run>/deploy/auth/, then `bao agent` in a throwaway container on the
#     stack's secrets network renders the engine and database values into
#     <run>/deploy/secrets/ (0600, named as slice 1's secret files) and
#     exits. Any failure shreds the partial output and fails. Prints the
#     directory.
#
#   bao-agent.sh rotate-put --env E --from DIR
#     Writes DIR/{ari_password,ami_password,engine_db_password} to
#     atsapbx/engine/{ari,ami,asterisk_engine} (field `password`) as the
#     AppRole `rotate` (rotate-engine-secrets.sh, task 2.5): a wrapped
#     secret_id unwrapped here, a login and the writes from a throwaway
#     client container on the secrets network (the role's secret_ids and
#     tokens are bound to it), each value read back, the token revoked and
#     the secret_id destroyed. Values go in on stdin, never as arguments.
#
#   bao-agent.sh shred-deploy --env E
#     Shreds <run>/deploy/secrets/ and <run>/deploy/auth/ (deploy.sh calls it
#     on exit, success or not).
#
# <run> is /run/atsapbx/<env> (tmpfs, the deploy user's 0750, made by
# bootstrap.sh's tmpfiles.d entry). Tokens travel in the environment of
# `docker exec`, never on a command line; nothing here prints a secret.
#
# For the K tests: ATSAPBX_ETC_DIR replaces /etc/atsapbx, ATSAPBX_RUN_DIR
# replaces <run>, BAO_CONTAINER the stack's openbao container, BAO_NETWORK
# its secrets network, BAO_AGENT_CONFIG_DIR deploy/openbao/agent, and
# BAO_ISSUER_TOKEN_FILE the issuer token file.
set -euo pipefail

die() { echo "bao-agent: $*" >&2; exit 1; }
USAGE="usage: bao-agent.sh app-secret-id|render-deploy|shred-deploy --env staging|production, or rotate-put --env E --from DIR"
CMD="${1:-}"; shift || true
ENV_NAME="" FROM=""
while [ $# -gt 0 ]; do
  case "$1" in
    --env) ENV_NAME="${2:-}"; shift 2 || die "$USAGE" ;;
    --from) FROM="${2:-}"; shift 2 || die "$USAGE" ;;
    *) die "$USAGE" ;;
  esac
done
case "$CMD" in app-secret-id | render-deploy | shred-deploy) ;; rotate-put) [ -d "$FROM" ] || die "rotate-put needs --from DIR" ;; *) die "$USAGE" ;; esac
case "$ENV_NAME" in staging | production) ;; *) die "$USAGE" ;; esac
[ "$(id -u)" -ne 0 ] || [ -n "${ATSAPBX_RUN_DIR:-}" ] || die "run as the stack's deploy user, not root"

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
HOST_ENV="${ATSAPBX_ETC_DIR:-/etc/atsapbx}/${ENV_NAME}/host.env"
[ -f "$HOST_ENV" ] || die "${HOST_ENV} missing: run bootstrap.sh --env ${ENV_NAME} on the host first"
hostenv() { awk -v k="$1" 'index($0, k "=") == 1 { v = substr($0, length(k) + 2) } END { print v }' "$HOST_ENV"; }
STACK_DIR="$(hostenv STACK_DIR)"
PROJECT="$(hostenv COMPOSE_PROJECT_NAME)"
RUN="${ATSAPBX_RUN_DIR:-/run/atsapbx/${ENV_NAME}}"
OUT="$RUN/deploy/secrets"

shred_dir() { # <dir>: shred every file in it, then remove it
  [ -d "$1" ] || return 0
  find "$1" -type f -exec shred -u {} + 2>/dev/null || find "$1" -type f -delete
  rm -rf "$1"
}

if [ "$CMD" = shred-deploy ]; then
  shred_dir "$OUT"
  shred_dir "$RUN/deploy/auth"
  exit 0
fi

[ -d "$RUN" ] && [ -w "$RUN" ] || die "${RUN} is missing or not writable: re-run bootstrap.sh --env ${ENV_NAME} on the host"
ISSUER_FILE="${BAO_ISSUER_TOKEN_FILE:-${STACK_DIR}/openbao/issuer.token}"
[ -s "$ISSUER_FILE" ] || die "no issuer token in ${ISSUER_FILE}: run bao-configure.sh --env ${ENV_NAME} on the host"
CTR="${BAO_CONTAINER:-}"
if [ -z "$CTR" ]; then
  CTR="$(docker ps -q --filter "label=com.docker.compose.project=${PROJECT}" --filter label=com.docker.compose.service=openbao)"
fi
[ -n "$CTR" ] || die "the openbao service is not running"

# issuer <bao args>: the bao CLI in the server container as the issuer.
issuer() { BAO_TOKEN="$(cat "$ISSUER_FILE")" docker exec -i -e BAO_TOKEN "$CTR" bao "$@"; }
# as_token <token> <bao args>: the same with another token.
as_token() { local t="$1"; shift; BAO_TOKEN="$t" docker exec -i -e BAO_TOKEN "$CTR" bao "$@"; }

[ "$(docker exec "$CTR" bao status -format=json 2>/dev/null | jq -r '.sealed')" = false ] \
  || die "OpenBao is sealed or not answering: unseal it first (docs/runbooks/openbao.md)"

# wrapped_secret_id <role>: a response-wrapped secret_id for <role>, the
# wrapping token's creation path checked. Prints the wrapping token.
wrapped_secret_id() {
  local role="$1" wrap path
  wrap="$(issuer write -wrap-ttl=60s -field=wrapping_token -f "auth/approle/role/${role}/secret-id")" \
    || die "the issuer could not mint a secret_id for ${role} (expired issuer token? re-run bao-configure.sh)"
  # The token goes in on stdin as JSON (the default policy grants lookup).
  path="$(WRAP="$wrap" jq -cn '{token: env.WRAP}' | issuer write -format=json sys/wrapping/lookup - 2>/dev/null \
    | jq -r '.data.creation_path // empty')" || true
  [ "$path" = "auth/approle/role/${role}/secret-id" ] \
    || die "refused: the wrapping token was created at '${path:-unknown}', not auth/approle/role/${role}/secret-id"
  printf '%s' "$wrap"
}

role_id() { issuer read -field=role_id "auth/approle/role/$1/role-id"; }

# install_secret <dir> <name> <mode>: stdin to <dir>/<name> atomically.
install_secret() {
  local tmp
  tmp="$(mktemp "$1/.$2.XXXXXX")"
  cat > "$tmp"
  chmod "$3" "$tmp"
  mv -f "$tmp" "$1/$2"
}

if [ "$CMD" = app-secret-id ]; then
  DIR="$RUN/app-agent"
  install -d -m 0750 "$DIR"
  wrap="$(wrapped_secret_id app)"
  answer="$(as_token "$wrap" unwrap -format=json)" || die "unwrapping the app secret_id failed (used or expired wrapping token)"
  wrap=""
  sid="$(jq -r '.data.secret_id // empty' <<<"$answer")"
  acc="$(jq -r '.data.secret_id_accessor // empty' <<<"$answer")"
  answer=""
  [ -n "$sid" ] && [ -n "$acc" ] || die "unexpected unwrap answer"
  old=""
  [ ! -s "$DIR/accessor" ] || old="$(cat "$DIR/accessor")"
  rid="$(role_id app)" && [ -n "$rid" ] || die "reading the app role_id failed (the files in ${DIR} are unchanged)"
  printf '%s' "$rid" | install_secret "$DIR" role_id 0640
  printf '%s' "$sid" | install_secret "$DIR" secret_id 0640
  sid=""
  printf '%s\n' "$acc" | install_secret "$DIR" accessor 0640
  if [ -n "$old" ] && [ "$old" != "$acc" ]; then
    issuer write auth/approle/role/app/secret-id-accessor/destroy secret_id_accessor="$old" >/dev/null 2>&1 \
      || echo "WARNING: could not destroy the previous app secret_id (already expired?)" >&2
  fi
  echo "app secret_id renewed in ${DIR}"
  exit 0
fi

NETWORK="${BAO_NETWORK:-${PROJECT}_secrets}"
IMAGE="$(docker inspect --format '{{.Config.Image}}' "$CTR")"
TLS_DIR="$(hostenv OPENBAO_TLS_DIR)"
# TLS_DIR is root:65532 0750, so the deploy user cannot stat ca.crt; the
# Docker daemon mounts it. --mount (not -v) refuses a missing source instead
# of creating a directory in its place.
[ -n "$TLS_DIR" ] || die "OPENBAO_TLS_DIR missing in host.env: re-run bootstrap.sh --env ${ENV_NAME}"
CA_MOUNT="type=bind,source=${TLS_DIR}/ca.crt,target=/openbao/tls/ca.crt,readonly"

if [ "$CMD" = rotate-put ]; then
  # client <bao args>: the bao CLI on the secrets network, as the server's
  # clients reach it (by name, trusting the stack's CA), token from BAO_TOKEN.
  client() {
    docker run --rm -i --network "$NETWORK" --read-only --cap-drop ALL --security-opt no-new-privileges:true \
      -e BAO_ADDR=https://openbao.internal:8200 -e BAO_CACERT=/openbao/tls/ca.crt -e BAO_TOKEN \
      --mount "$CA_MOUNT" "$IMAGE" "$@"
  }
  declare -A ENTRY=([ari_password]=engine/ari [ami_password]=engine/ami [engine_db_password]=engine/asterisk_engine)
  for f in "${!ENTRY[@]}"; do
    v="$(cat "$FROM/$f" 2>/dev/null || true)"
    [ "${#v}" -ge 32 ] && [[ "$v" =~ ^[A-Za-z0-9_-]+$ ]] || die "${FROM}/${f} is missing or malformed"
  done
  v=""
  rid="$(role_id rotate)"
  wrap="$(wrapped_secret_id rotate)"
  answer="$(as_token "$wrap" unwrap -format=json)" || die "unwrapping the rotate secret_id failed"
  wrap=""
  acc="$(jq -r '.data.secret_id_accessor // empty' <<<"$answer")"
  tok="$(jq -r '.data.secret_id // empty' <<<"$answer" | BAO_TOKEN="" client write -format=json auth/approle/login \
    role_id="$rid" secret_id=- | jq -r '.auth.client_token // empty')" || true
  answer=""
  [ -n "$tok" ] || die "the rotate role's login was refused"
  rc=0
  for f in "${!ENTRY[@]}"; do
    path="${ENTRY[$f]}"
    if ! jq -cn --rawfile v "$FROM/$f" '{password: $v}' | BAO_TOKEN="$tok" client kv put -mount=atsapbx "$path" - >/dev/null; then
      echo "bao-agent: writing atsapbx/${path} failed" >&2; rc=1; break
    fi
    got="$(BAO_TOKEN="$tok" client kv get -format=json -mount=atsapbx "$path" | jq -r '.data.data.password // empty')"
    if [ "$got" != "$(cat "$FROM/$f")" ]; then echo "bao-agent: atsapbx/${path} read-back differs" >&2; rc=1; break; fi
    echo "atsapbx/${path}: written"
  done
  got=""
  BAO_TOKEN="$tok" client token revoke -self >/dev/null 2>&1 || true
  tok=""
  [ -z "$acc" ] || issuer write auth/approle/role/rotate/secret-id-accessor/destroy secret_id_accessor="$acc" >/dev/null 2>&1 || true
  exit "$rc"
fi

# render-deploy
CONF_DIR="${BAO_AGENT_CONFIG_DIR:-$HERE/openbao/agent}"
[ -f "$CONF_DIR/deploy.hcl" ] || die "${CONF_DIR}/deploy.hcl missing (deploy bundle)"
EXPECT=(ari_password ami_password engine_db_password postgres_password app_db_password worker_db_password)

shred_dir "$OUT"
shred_dir "$RUN/deploy/auth"
install -d -m 0700 "$RUN/deploy" "$RUN/deploy/auth" "$OUT"
rid="$(role_id deploy)" && [ -n "$rid" ] || die "reading the deploy role_id failed"
printf '%s' "$rid" | install_secret "$RUN/deploy/auth" role_id 0600
wrapped_secret_id deploy | install_secret "$RUN/deploy/auth" secret_id 0600

log="$(mktemp)"
trap 'rm -f "$log"' EXIT
if ! docker run --rm --name "${PROJECT}-deploy-agent-$$" --network "$NETWORK" \
  --user "$(id -u):$(id -g)" --read-only --cap-drop ALL --security-opt no-new-privileges:true \
  -e BAO_ADDR=https://openbao.internal:8200 -e BAO_CACERT=/openbao/tls/ca.crt \
  --mount "$CA_MOUNT" -v "$CONF_DIR/deploy.hcl:/openbao/agent/deploy.hcl:ro" \
  -v "$RUN/deploy:/run/atsapbx/deploy" \
  "$IMAGE" agent -config=/openbao/agent/deploy.hcl > "$log" 2>&1; then
  shred_dir "$OUT"
  shred_dir "$RUN/deploy/auth"
  # The Agent's log names paths and errors, never values.
  grep -E '\[ERROR\]' "$log" | tail -5 >&2 || tail -5 "$log" >&2
  die "the deploy's Agent failed to render the engine values (missing KV entry? sealed?)"
fi
shred_dir "$RUN/deploy/auth"
DB_SOURCE="$(cat "$OUT/db_source" 2>/dev/null || true)"
case "$DB_SOURCE" in
  kv) ;;
  static) EXPECT=("${EXPECT[@]/app_db_password/}"); EXPECT=("${EXPECT[@]/worker_db_password/}") ;;
  *) shred_dir "$OUT"; die "the deploy's Agent rendered no valid db_source" ;;
esac
for f in "${EXPECT[@]}"; do
  [ -n "$f" ] || continue
  [ -s "$OUT/$f" ] || { shred_dir "$OUT"; die "the deploy's Agent rendered no ${f}"; }
done
echo "$OUT"
