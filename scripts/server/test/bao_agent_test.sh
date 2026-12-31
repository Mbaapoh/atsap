#!/usr/bin/env bash
# K tier for the OpenBao Agents (prod-readiness tasks 2.4 and 2.5, design
# D14.5): a throwaway server from our image, initialised and configured by
# bao-init.sh/bao-configure.sh as on staging, then
#   - bao-migrate-secrets.sh copies a stack's files into KV unchanged,
#     leaves equal entries alone, refuses a conflicting one (naming it, no
#     value printed) and writes the marker;
#   - bao-agent.sh app-secret-id mints, checks and unwraps the app's
#     secret_id (0640) and destroys the previous one;
#   - the app's Agent (deploy/openbao/agent/app.hcl, as the overlay compose
#     runs it) renders every file the app reads, 0400, with the migrated
#     values, then the .ready marker the healthcheck tests;
#   - bao-agent.sh render-deploy renders the engine values with the
#     deploy's one-use secret_id and leaves no auth file; a missing KV
#     field fails it with nothing left behind;
#   - bao-agent.sh rotate-put writes new engine values as `rotate`;
#   - render-engine-conf.sh --no-generate renders from the Agent's output.
#
# Needs Docker and jq. OPENBAO_SERVER_IMAGE skips the build.
set -euo pipefail
cd "$(dirname "$0")/../../.."
ROOT="$PWD"
# shellcheck source=scripts/server/test/lib.sh
. scripts/server/test/lib.sh

docker info >/dev/null 2>&1 || { echo "Docker is not available"; exit 1; }
ID="atsapbx-bao-agent-test-$$"
IMAGE="${OPENBAO_SERVER_IMAGE:-$ID:image}"
W="$(mktemp -d)" # survives the tests
CTR="$ID" NET="$ID-net"

cleanup() {
  docker rm -f "$CTR" "$ID-agent" "$ID-pg" >/dev/null 2>&1 || true
  docker volume rm "$ID-secrets" >/dev/null 2>&1 || true
  docker network rm "$NET" >/dev/null 2>&1 || true
  docker volume rm "$ID-data" "$ID-audit" >/dev/null 2>&1 || true
  [ -n "${OPENBAO_SERVER_IMAGE:-}" ] || docker rmi "$IMAGE" >/dev/null 2>&1 || true
  rm -rf "$W"
}
trap cleanup EXIT

[ -n "${OPENBAO_SERVER_IMAGE:-}" ] || docker build -q -t "$IMAGE" deploy/openbao >/dev/null
bash scripts/server/bootstrap.sh --env staging --openbao-tls "$W/ca" "$W/tls"
chmod 0444 "$W/tls/server.key"
chmod 0755 "$W/tls"
mkdir -m 0700 "$W/unseal"
docker network create --internal "$NET" >/dev/null
SUBNET="$(docker network inspect "$NET" --format '{{(index .IPAM.Config 0).Subnet}}')"
docker run -d --name "$CTR" --network "$NET" --network-alias openbao.internal \
  --read-only --cap-drop ALL --security-opt no-new-privileges:true \
  -e BAO_ADDR=https://127.0.0.1:8200 -e BAO_CACERT=/openbao/tls/ca.crt -e BAO_TLS_SERVER_NAME=openbao.internal \
  -v "$ID-data:/openbao/data" -v "$ID-audit:/openbao/audit" \
  -v "$PWD/deploy/openbao/openbao.hcl:/openbao/config/openbao.hcl:ro" -v "$W/tls:/openbao/tls:ro" \
  "$IMAGE" >/dev/null
for i in $(seq 1 60); do
  docker exec "$CTR" /usr/bin/bao read -format=json sys/health sealedcode=200 uninitcode=200 >/dev/null 2>&1 && break
  [ "$i" -lt 60 ] || { docker logs "$CTR" 2>&1 | tail -20; exit 1; }
  sleep 1
done
BAO_CONTAINER="$CTR" BAO_UNSEAL_KEY_FILE="$W/unseal/unseal.key" BAO_SECRETS_CIDR="$SUBNET" \
  BAO_ISSUER_TOKEN_FILE="$W/issuer.token" bash scripts/server/bao-init.sh --env staging >/dev/null

# The stack as slice 1 left it: secrets/ and .env, plus an etc and a run dir.
STACK="$W/stack" ETC="$W/etc" RUN="$W/run"
mkdir -p "$STACK/secrets" "$ETC/staging" "$RUN"
chmod 0700 "$STACK/secrets"
gen() { openssl rand -base64 32 | tr '+/' '-_' | tr -d '=\n'; }
for f in ari_password ami_password engine_db_password app_db_password worker_db_password postgres_password; do
  gen > "$STACK/secrets/$f"
done
s() { cat "$STACK/secrets/$1"; }
JWT_FIXTURE="$(gen)" # generated per run: no key-shaped literal in the tree
MEDIA_SIGNING_FIXTURE="$(openssl rand -hex 32)"
cat > "$STACK/.env" <<EOF
POSTGRES_USER=asterisk
POSTGRES_PASSWORD=$(s postgres_password)
ARI_USERNAME=voipapp
ARI_PASSWORD=$(s ari_password)
AMI_USERNAME=voipapp
AMI_PASSWORD=$(s ami_password)
DATABASE_URL=postgres://atsapbx_app:$(s app_db_password)@postgres:5432/atsapbx?sslmode=disable
DATABASE_WORKER_URL=postgres://atsap_outbox_worker:$(s worker_db_password)@postgres:5432/atsapbx?sslmode=disable
ATSAPBX_JWT_KEY=${JWT_FIXTURE}
ATSAPBX_JWT_PREVIOUS_KEYS=
ATSAPBX_LICENSE_TOKEN=licence-k-tier-token
ATSAPBX_MEDIA_SIGNING_KEY=${MEDIA_SIGNING_FIXTURE}
EOF
bash scripts/server/bootstrap.sh --env staging --print-host-env \
  | sed -e "s|^STACK_DIR=.*|STACK_DIR=$STACK|" -e "s|^OPENBAO_TLS_DIR=.*|OPENBAO_TLS_DIR=$W/tls|" > "$ETC/staging/host.env"

# root_from_key: a root token generated with the unseal key (as the
# migration does on staging).
root_from_key() {
  local att otp nonce enc b64 tok i out=""
  att="$(docker exec "$CTR" bao write -format=json -f sys/generate-root/attempt)"
  otp="$(jq -r .data.otp <<<"$att")" nonce="$(jq -r .data.nonce <<<"$att")"
  enc="$(tr -d '\n' < "$W/unseal/unseal.key" | docker exec -i "$CTR" bao write -format=json sys/generate-root/update \
    nonce="$nonce" key=- | jq -r .data.encoded_token)"
  b64="$enc"; while [ $(( ${#b64} % 4 )) -ne 0 ]; do b64+="="; done
  enc="$(printf '%s' "$b64" | base64 -d | od -An -v -tx1 | tr -d ' \n')"
  tok="$(printf '%s' "$otp" | od -An -v -tx1 | tr -d ' \n')"
  for ((i = 0; i < ${#enc}; i += 2)); do printf -v out '%s\\x%02x' "$out" $(( 0x${enc:i:2} ^ 0x${tok:i:2} )); done
  printf '%b' "$out"
}
ROOT_TOKEN="$(root_from_key)"
rootbao() { docker exec -i -e BAO_TOKEN="$ROOT_TOKEN" "$CTR" bao "$@"; }
kv() { rootbao kv get -format=json -mount=atsapbx "$1" | jq -r ".data.data.$2"; }

migrate() {
  BAO_TOKEN="$ROOT_TOKEN" BAO_CONTAINER="$CTR" BAO_STACK_DIR="$STACK" ATSAPBX_ETC_DIR="$ETC" \
    bash scripts/server/bao-migrate-secrets.sh --env staging --keep-root-token
}
agent() { # <bao-agent.sh args>
  ATSAPBX_ETC_DIR="$ETC" ATSAPBX_RUN_DIR="$RUN" BAO_CONTAINER="$CTR" BAO_NETWORK="$NET" \
    BAO_ISSUER_TOKEN_FILE="$W/issuer.token" BAO_AGENT_CONFIG_DIR="$ROOT/deploy/openbao/agent" \
    bash scripts/server/bao-agent.sh "$@"
}
secret_values() { cat "$STACK"/secrets/* "$W/issuer.token"; grep -E '^(ATSAPBX_JWT_KEY|ATSAPBX_LICENSE_TOKEN|ATSAPBX_MEDIA_SIGNING_KEY)=' "$STACK/.env" | cut -d= -f2-; }
assert_no_secret_in() { # <file>
  local v
  while IFS= read -r v; do [ -z "$v" ] || assert_not_contains "$1" "$v"; done < <(secret_values)
}

test_migrate_copies_unchanged_and_prints_no_value() {
  migrate > "$T/out" 2>&1 || { cat "$T/out" >&2; fail "migrate"; }
  assert_eq "$(kv engine/ari password)" "$(s ari_password)" "engine/ari"
  assert_eq "$(kv engine/ami password)" "$(s ami_password)" "engine/ami"
  assert_eq "$(kv engine/asterisk_engine password)" "$(s engine_db_password)" "engine/asterisk_engine"
  assert_eq "$(kv app/database app_password)" "$(s app_db_password)" "app/database app"
  assert_eq "$(kv app/database worker_password)" "$(s worker_db_password)" "app/database worker"
  assert_eq "$(kv deploy/postgres password)" "$(s postgres_password)" "deploy/postgres"
  assert_eq "$(kv app/jwt private_key)" "$JWT_FIXTURE" "app/jwt"
  assert_eq "$(kv app/jwt previous_keys)" "" "app/jwt previous (empty field)"
  assert_eq "$(kv app/licence token)" licence-k-tier-token "app/licence"
  assert_eq "$(kv app/media_signing key)" "$MEDIA_SIGNING_FIXTURE" "app/media_signing"
  assert_eq "$(kv app/smtp user)" "" "app/smtp user (empty field)"
  assert_eq "$(kv app/google_oidc client_secret)" "" "google (empty field)"
  assert_contains "$ETC/staging/openbao-migrated" "migrated "
  assert_no_secret_in "$T/out"
}

test_migrate_again_is_unchanged() {
  local v1 v2
  v1="$(rootbao kv metadata get -format=json -mount=atsapbx engine/ari | jq -r .data.current_version)"
  migrate > "$T/out" 2>&1 || { cat "$T/out" >&2; fail "second migrate"; }
  v2="$(rootbao kv metadata get -format=json -mount=atsapbx engine/ari | jq -r .data.current_version)"
  assert_eq "$v2" "$v1" "no new version"
  assert_contains "$T/out" "atsapbx/engine/ari: unchanged"
}

test_migrate_refuses_a_conflict_and_writes_nothing() {
  local saved
  saved="$(s ami_password)"
  gen > "$STACK/secrets/ami_password"
  sed -i "s|^AMI_PASSWORD=.*|AMI_PASSWORD=$(s ami_password)|" "$STACK/.env"
  if migrate > "$T/out" 2>&1; then fail "a conflicting value was accepted"; fi
  assert_contains "$T/out" "atsapbx/engine/ami already holds other values"
  assert_eq "$(kv engine/ami password)" "$saved" "KV kept"
  assert_no_secret_in "$T/out"
  printf '%s' "$saved" > "$STACK/secrets/ami_password"
  sed -i "s|^AMI_PASSWORD=.*|AMI_PASSWORD=${saved}|" "$STACK/.env"
}

test_migrate_refuses_env_and_files_disagreeing() {
  cp "$STACK/.env" "$T/env.saved"
  sed -i "s|^ARI_PASSWORD=.*|ARI_PASSWORD=$(gen)|" "$STACK/.env"
  if migrate > "$T/out" 2>&1; then fail "a half rotation was migrated"; fi
  assert_contains "$T/out" "ARI_PASSWORD differs from secrets/ari_password"
  cp "$T/env.saved" "$STACK/.env"
}

test_app_secret_id_and_previous_destroyed() {
  agent app-secret-id --env staging > "$T/out" 2>&1 || { cat "$T/out" >&2; fail "app-secret-id"; }
  assert_eq "$(mode_of "$RUN/app-agent/secret_id")" 640 "secret_id mode"
  assert_eq "$(mode_of "$RUN/app-agent/role_id")" 640 "role_id mode"
  assert_no_secret_in "$T/out"
  assert_not_contains "$T/out" "$(cat "$RUN/app-agent/secret_id")"
  local old_acc
  old_acc="$(cat "$RUN/app-agent/accessor")"
  agent app-secret-id --env staging > "$T/out2" 2>&1 || { cat "$T/out2" >&2; fail "app-secret-id 2"; }
  [ "$(cat "$RUN/app-agent/accessor")" != "$old_acc" ] || fail "the accessor did not change"
  if rootbao write -format=json auth/approle/role/app/secret-id-accessor/lookup secret_id_accessor="$old_acc" >/dev/null 2>&1; then
    fail "the previous secret_id was not destroyed"
  fi
}

test_app_agent_renders_every_file() {
  docker volume rm "$ID-secrets" >/dev/null 2>&1 || true
  docker volume create --driver local --opt type=tmpfs --opt device=tmpfs \
    --opt o=uid=65532,gid=65532,mode=0700,size=1m "$ID-secrets" >/dev/null
  docker run -d --name "$ID-agent" --network "$NET" --read-only --cap-drop ALL --security-opt no-new-privileges:true \
    --group-add "$(id -g)" -e BAO_ADDR=https://openbao.internal:8200 -e BAO_CACERT=/openbao/tls/ca.crt \
    -v "$ROOT/deploy/openbao/agent/app.hcl:/openbao/agent/app.hcl:ro" -v "$W/tls/ca.crt:/openbao/tls/ca.crt:ro" \
    -v "$RUN/app-agent:/run/atsapbx/agent-auth:ro" \
    -v "$ID-secrets:/run/atsapbx/secrets" \
    "$IMAGE" agent -config=/openbao/agent/app.hcl >/dev/null
  local i ok=0
  for i in $(seq 1 30); do
    docker exec "$ID-agent" /usr/bin/bao policy fmt /run/atsapbx/secrets/.ready >/dev/null 2>&1 && { ok=1; break; }
    sleep 1
  done
  [ "$ok" -eq 1 ] || { docker logs "$ID-agent" 2>&1 | tail -20 >&2; fail "the Agent never became healthy"; }
  rd() { docker cp "$ID-agent:/run/atsapbx/secrets/$1" - | tar -xO; }
  assert_eq "$(rd ari_password)" "$(s ari_password)" "ari_password"
  assert_eq "$(rd ami_password)" "$(s ami_password)" "ami_password"
  assert_eq "$(rd database_password)" "$(s app_db_password)" "database_password"
  assert_eq "$(rd database_worker_password)" "$(s worker_db_password)" "database_worker_password"
  assert_eq "$(rd jwt_key)" "$JWT_FIXTURE" "jwt_key"
  assert_eq "$(rd licence_token)" licence-k-tier-token "licence_token"
  assert_eq "$(rd media_signing_key)" "$MEDIA_SIGNING_FIXTURE" "media_signing_key"
  assert_eq "$(rd smtp_user)" "" "smtp_user (empty: unset)"
  docker cp "$ID-agent:/run/atsapbx/secrets" "$T/" >/dev/null
  for f in jwt_key jwt_previous_keys smtp_user smtp_password google_oidc_client_secret licence_token media_signing_key \
    ari_password ami_password database_password database_worker_password; do
    [ -f "$T/secrets/$f" ] || fail "$f not rendered"
    assert_eq "$(mode_of "$T/secrets/$f")" 400 "$f mode"
  done
  assert_contains "$T/secrets/.ready" "# engine/ari 1"
  # The API proxy on the socket answers with the Agent's own token (the
  # app's Transit calls, 2.7): a path the app policy reads works through it.
  docker exec -e BAO_ADDR=unix:///run/atsapbx/secrets/agent.sock "$ID-agent" \
    /usr/bin/bao read -format=json transit/keys/atsapbx-storage-kek > "$T/proxy" 2>&1 \
    || { cat "$T/proxy" >&2; fail "the API proxy socket did not answer"; }
  assert_eq "$(jq -r .data.type "$T/proxy")" aes256-gcm96 "Transit key read through the proxy"
  docker rm -f "$ID-agent" >/dev/null
  docker volume rm "$ID-secrets" >/dev/null 2>&1 || true
}

# pbx-voicemail 4.4: an already-migrated stack (secrets/ shredded, marker
# present, no app/media_signing in KV yet) seeds app/media_signing without
# overwriting any existing KV entry, and the app's Agent then renders
# media_signing_key and .ready.
test_migrate_add_missing_on_already_migrated_stack() {
  local ari_v1 ari_v2 gen_key ms_v1 ms_v2 i ok=0
  ari_v1="$(rootbao kv metadata get -format=json -mount=atsapbx engine/ari | jq -r .data.current_version)"

  # Simulate a stack migrated before pbx-voicemail 4.4: secrets/ shredded,
  # ATSAPBX_MEDIA_SIGNING_KEY stripped from .env, app/media_signing absent.
  mv "$STACK/secrets" "$T/secrets.saved"
  cp "$STACK/.env" "$T/env.saved"
  grep -v '^ATSAPBX_MEDIA_SIGNING_KEY=' "$T/env.saved" > "$STACK/.env"
  rootbao kv metadata delete -mount=atsapbx app/media_signing >/dev/null
  if rootbao kv get -format=json -mount=atsapbx app/media_signing >/dev/null 2>&1; then
    fail "app/media_signing was not deleted for the migrated-stack fixture"
  fi

  BAO_TOKEN="$ROOT_TOKEN" BAO_CONTAINER="$CTR" BAO_STACK_DIR="$STACK" ATSAPBX_ETC_DIR="$ETC" \
    bash scripts/server/bao-migrate-secrets.sh --env staging --add-missing --keep-root-token > "$T/out" 2>&1 \
    || { cat "$T/out" >&2; fail "bao-migrate-secrets --add-missing"; }
  assert_contains "$T/out" "atsapbx/app/media_signing: written (generated)"
  gen_key="$(kv app/media_signing key)"
  [[ "$gen_key" =~ ^[0-9a-f]{64}$ ]] || fail "generated app/media_signing key is not 64 hex chars"
  assert_not_contains "$T/out" "$gen_key"

  ari_v2="$(rootbao kv metadata get -format=json -mount=atsapbx engine/ari | jq -r .data.current_version)"
  assert_eq "$ari_v2" "$ari_v1" "existing KV entries untouched"

  # Idempotent both with --add-missing and when re-run on an already-migrated stack.
  ms_v1="$(rootbao kv metadata get -format=json -mount=atsapbx app/media_signing | jq -r .data.current_version)"
  BAO_TOKEN="$ROOT_TOKEN" BAO_CONTAINER="$CTR" BAO_STACK_DIR="$STACK" ATSAPBX_ETC_DIR="$ETC" \
    bash scripts/server/bao-migrate-secrets.sh --env staging --add-missing --keep-root-token > "$T/out2" 2>&1 \
    || { cat "$T/out2" >&2; fail "second --add-missing"; }
  assert_contains "$T/out2" "atsapbx/app/media_signing: unchanged"
  migrate > "$T/out3" 2>&1 || { cat "$T/out3" >&2; fail "re-run migrate without secrets/"; }
  assert_contains "$T/out3" "atsapbx/app/media_signing: unchanged"
  ms_v2="$(rootbao kv metadata get -format=json -mount=atsapbx app/media_signing | jq -r .data.current_version)"
  assert_eq "$ms_v2" "$ms_v1" "app/media_signing version unchanged on re-run"
  assert_eq "$(kv app/media_signing key)" "$gen_key" "app/media_signing value preserved"

  # The app's Agent renders media_signing_key and .ready from the seeded entry.
  docker volume rm "$ID-secrets" >/dev/null 2>&1 || true
  docker volume create --driver local --opt type=tmpfs --opt device=tmpfs \
    --opt o=uid=65532,gid=65532,mode=0700,size=1m "$ID-secrets" >/dev/null
  docker run -d --name "$ID-agent" --network "$NET" --read-only --cap-drop ALL --security-opt no-new-privileges:true \
    --group-add "$(id -g)" -e BAO_ADDR=https://openbao.internal:8200 -e BAO_CACERT=/openbao/tls/ca.crt \
    -v "$ROOT/deploy/openbao/agent/app.hcl:/openbao/agent/app.hcl:ro" -v "$W/tls/ca.crt:/openbao/tls/ca.crt:ro" \
    -v "$RUN/app-agent:/run/atsapbx/agent-auth:ro" \
    -v "$ID-secrets:/run/atsapbx/secrets" \
    "$IMAGE" agent -config=/openbao/agent/app.hcl >/dev/null
  for i in $(seq 1 30); do
    docker exec "$ID-agent" /usr/bin/bao policy fmt /run/atsapbx/secrets/.ready >/dev/null 2>&1 && { ok=1; break; }
    sleep 1
  done
  [ "$ok" -eq 1 ] || { docker logs "$ID-agent" 2>&1 | tail -20 >&2; fail "Agent never became healthy after --add-missing"; }
  rd() { docker cp "$ID-agent:/run/atsapbx/secrets/$1" - | tar -xO; }
  assert_eq "$(rd media_signing_key)" "$gen_key" "rendered media_signing_key matches seeded KV"
  docker cp "$ID-agent:/run/atsapbx/secrets" "$T/" >/dev/null
  assert_eq "$(mode_of "$T/secrets/media_signing_key")" 400 "media_signing_key mode"
  assert_contains "$T/secrets/.ready" "# app/media_signing 1"
  docker rm -f "$ID-agent" >/dev/null
  docker volume rm "$ID-secrets" >/dev/null 2>&1 || true

  # Restore stack files and original fixture value for remaining tests.
  mv "$T/secrets.saved" "$STACK/secrets"
  mv "$T/env.saved" "$STACK/.env"
  SAVED="$MEDIA_SIGNING_FIXTURE" jq -cn '{key: env.SAVED}' | rootbao kv put -mount=atsapbx app/media_signing - >/dev/null
}

test_render_deploy_one_shot() {
  local out
  out="$(agent render-deploy --env staging 2> "$T/err")" || { cat "$T/err" >&2; fail "render-deploy"; }
  assert_eq "$(tail -n 1 <<<"$out")" "$RUN/deploy/secrets" "printed directory"
  for f in ari_password ami_password engine_db_password postgres_password app_db_password worker_db_password; do
    assert_eq "$(cat "$RUN/deploy/secrets/$f")" "$(s "$f")" "$f"
    assert_eq "$(mode_of "$RUN/deploy/secrets/$f")" 600 "$f mode"
  done
  [ ! -e "$RUN/deploy/auth" ] || fail "the deploy's auth files were left behind"
  printf '%s\n' "$out" > "$T/out"; cat "$T/err" >> "$T/out"
  assert_no_secret_in "$T/out"
  # render-engine-conf from the Agent's output, never generating.
  bash scripts/server/render-engine-conf.sh --templates core/conf.prod --secrets "$RUN/deploy/secrets" --no-generate \
    --out "$T/engine-conf" --env-file "$STACK/.env" --env-file "$ETC/staging/host.env" > "$T/r" 2>&1 \
    || { cat "$T/r" >&2; fail "render from the Agent's output"; }
  assert_contains "$T/engine-conf/ari.conf" "$(s ari_password)"
  assert_not_contains "$T/r" "generated secret"
  agent shred-deploy --env staging
  [ ! -e "$RUN/deploy/secrets" ] || fail "shred-deploy left the output"
}

test_render_deploy_fails_on_a_missing_field_and_leaves_nothing() {
  local saved
  saved="$(kv engine/asterisk_engine password)"
  jq -cn '{other: "x"}' | rootbao kv put -mount=atsapbx engine/asterisk_engine - >/dev/null
  if agent render-deploy --env staging > "$T/out" 2>&1; then fail "rendered with a missing field"; fi
  assert_contains "$T/out" "failed to render"
  [ ! -e "$RUN/deploy/secrets" ] || fail "partial output left behind"
  [ ! -e "$RUN/deploy/auth" ] || fail "auth left behind"
  SAVED="$saved" jq -cn '{password: env.SAVED}' | rootbao kv put -mount=atsapbx engine/asterisk_engine - >/dev/null
}

# Task 2.6 end to end: Postgres from the bundle's init scripts, the app's
# real Agent, the deploy's one-shot Agent and privileged stage, and the
# three steps of bao-db-static.sh.
test_db_static_end_to_end() {
  local pgsuper; pgsuper="$(s postgres_password)"
  docker run -d --name "$ID-pg" --network "$NET" --network-alias postgres -e POSTGRES_DB=asterisk \
    -e POSTGRES_USER=asterisk -e POSTGRES_PASSWORD="$pgsuper" \
    -v "$ROOT/deploy/postgres/init:/docker-entrypoint-initdb.d:ro" postgres:16-alpine >/dev/null
  local i
  for i in $(seq 1 60); do
    docker exec "$ID-pg" psql -U asterisk -d atsapbx -qAtc 'select 1' >/dev/null 2>&1 && break
    sleep 1
  done
  stage() { # <secrets dir> [--static-roles]
    local d="$1"; shift
    bash scripts/server/set-db-roles.sh --container "$ID-pg" --secrets "$d" --superuser asterisk "$@"
  }
  # The privileged stage as on a migrated stack: from the deploy's Agent.
  local out; out="$(agent render-deploy --env staging 2>/dev/null | tail -n 1)"
  assert_eq "$(cat "$out/db_source")" kv "db_source before the switch"
  assert_eq "$(cat "$out/bao_rotator_password")" "" "no rotator password yet"
  stage "$out" > "$T/stage0" 2>&1 || { cat "$T/stage0" >&2; fail "stage before prepare"; }
  agent shred-deploy --env staging

  # The app's Agent, as in the stack.
  docker volume rm "$ID-secrets" >/dev/null 2>&1 || true
  docker volume create --driver local --opt type=tmpfs --opt device=tmpfs \
    --opt o=uid=65532,gid=65532,mode=0700,size=1m "$ID-secrets" >/dev/null
  agent app-secret-id --env staging >/dev/null
  docker run -d --name "$ID-agent" --network "$NET" --read-only --cap-drop ALL --security-opt no-new-privileges:true \
    --group-add "$(id -g)" -e BAO_ADDR=https://openbao.internal:8200 -e BAO_CACERT=/openbao/tls/ca.crt \
    -v "$ROOT/deploy/openbao/agent/app.hcl:/openbao/agent/app.hcl:ro" -v "$W/tls/ca.crt:/openbao/tls/ca.crt:ro" \
    -v "$RUN/app-agent:/run/atsapbx/agent-auth:ro" -v "$ID-secrets:/run/atsapbx/secrets" \
    "$IMAGE" agent -config=/openbao/agent/app.hcl >/dev/null
  rd() { docker cp "$ID-agent:/run/atsapbx/secrets/$1" - 2>/dev/null | tar -xO 2>/dev/null; }
  for i in $(seq 1 30); do [ -n "$(rd .ready)" ] && break; sleep 1; done
  assert_eq "$(rd database_password)" "$(s app_db_password)" "database_password from KV before the switch"

  dbstatic() { # <step>
    BAO_TOKEN="$ROOT_TOKEN" BAO_CONTAINER="$CTR" BAO_PG_CONTAINER="$ID-pg" BAO_AGENT_CONTAINER="$ID-agent" \
      BAO_NETWORK="$NET" BAO_STACK_DIR="$STACK" BAO_SITE="" ATSAPBX_ETC_DIR="$ETC" \
      bash scripts/server/bao-db-static.sh --env staging "$1" --keep-root-token
  }
  dbstatic --prepare > "$T/prep" 2>&1 || { cat "$T/prep" >&2; fail "--prepare"; }
  assert_contains "$T/prep" "bao_rotator_password written"
  if dbstatic --enable > "$T/early" 2>&1; then fail "--enable ran before the deploy created the rotator"; fi
  assert_contains "$T/early" "role atsap_bao_rotator missing"

  out="$(agent render-deploy --env staging 2>/dev/null | tail -n 1)"
  local rotator_first; rotator_first="$(cat "$out/bao_rotator_password")"
  [ "${#rotator_first}" -ge 32 ] || fail "the deploy's Agent rendered no rotator password"
  stage "$out" > "$T/stage1" 2>&1 || { cat "$T/stage1" >&2; fail "stage after prepare"; }
  assert_contains "$T/stage1" "role atsap_bao_rotator: created"
  agent shred-deploy --env staging

  dbstatic --enable > "$T/enable" 2>&1 || { cat "$T/enable" >&2; fail "--enable"; }
  assert_contains "$T/enable" "rotate-root"
  assert_contains "$T/enable" "source=static"
  assert_contains "$T/enable" "static roles in charge"
  local app_pw; app_pw="$(rootbao read -field=password database/static-creds/app)"
  assert_eq "$(rd database_password)" "$app_pw" "database_password from the static role"
  assert_eq "$(rd database_worker_password)" "$(rootbao read -field=password database/static-creds/worker)" "worker from the static role"
  [ "$app_pw" != "$(s app_db_password)" ] || fail "the static role did not rotate atsapbx_app"
  assert_contains <(rd .ready) "# database/app "
  assert_eq "$(rootbao read -format=json database/static-roles/app | jq -r .data.rotation_period)" 86400 "staging rotates daily"
  assert_eq "$(rootbao kv get -format=json -mount=atsapbx deploy/postgres | jq -r '.data.data.bao_rotator_password // "gone"')" gone \
    "the first rotator password removed from KV"

  # The next deploy: db_source=static, the app role files empty, the stage
  # leaves both roles to OpenBao.
  out="$(agent render-deploy --env staging 2>/dev/null | tail -n 1)" || fail "render-deploy after the switch"
  assert_eq "$(cat "$out/db_source")" static "db_source after the switch"
  assert_eq "$(cat "$out/app_db_password")" "" "app_db_password empty after the switch"
  stage "$out" --static-roles > "$T/stage2" 2>&1 || { cat "$T/stage2" >&2; fail "stage after the switch"; }
  assert_contains "$T/stage2" "passwords owned by OpenBao"
  assert_contains "$T/stage2" "role atsap_bao_rotator: exists, password left to OpenBao"
  agent shred-deploy --env staging

  dbstatic --rotate-now > "$T/rotate" 2>&1 || { cat "$T/rotate" >&2; fail "--rotate-now"; }
  assert_contains "$T/rotate" "previous passwords refused"
  [ "$(rd database_password)" != "$app_pw" ] || fail "the Agent kept the previous password after --rotate-now"
  assert_eq "$(rd database_password)" "$(rootbao read -field=password database/static-creds/app)" "rendered the rotated password"

  dbstatic --enable > "$T/again" 2>&1 || { cat "$T/again" >&2; fail "--enable again"; }
  assert_contains "$T/again" "exists (unchanged)"
  assert_contains "$T/again" "already source=static"

  # A run that stopped between the config and rotate-root: the rotator's
  # password is still the first one, in KV. A re-run must rotate it before
  # removing it from KV.
  local known; known="$(gen)"
  printf "ALTER ROLE atsap_bao_rotator PASSWORD '%s';\n" "$known" | docker exec -i "$ID-pg" psql -X -q -U asterisk -d postgres
  printf '%s' "$known" | rootbao write database/config/atsapbx password=- >/dev/null
  rootbao kv get -format=json -mount=atsapbx deploy/postgres | jq -c --arg p "$known" '.data.data + {bao_rotator_password: $p}' \
    | rootbao kv put -mount=atsapbx deploy/postgres - >/dev/null
  dbstatic --enable > "$T/rerun" 2>&1 || { cat "$T/rerun" >&2; fail "--enable after a stopped rotate-root"; }
  assert_contains "$T/rerun" "password rotated by OpenBao (rotate-root)"
  assert_contains "$T/rerun" "first rotator password removed"
  if printf '%s\n' "$known" | docker run --rm -i --network "$NET" --entrypoint sh postgres:16-alpine -c \
    'IFS= read -r PGPASSWORD; export PGPASSWORD; psql -X -w -h postgres -U atsap_bao_rotator -d atsapbx -c "select 1"' >/dev/null 2>&1; then
    fail "the rotator still accepts the password that sat in KV"
  fi
  assert_not_contains "$T/rerun" "$known"

  local f v
  for f in "$T"/prep "$T"/enable "$T"/rotate "$T"/again "$T"/stage1 "$T"/stage2; do
    assert_no_secret_in "$f"
    for v in "$rotator_first" "$app_pw"; do assert_not_contains "$f" "$v"; done
  done
  docker rm -f "$ID-agent" "$ID-pg" >/dev/null
  docker volume rm "$ID-secrets" >/dev/null 2>&1 || true
}

# On the host the TLS directory is root:65532 0750: the deploy user cannot
# even stat ca.crt. The Docker daemon mounts it all the same.
test_render_deploy_with_an_unreadable_tls_dir() {
  local me rc=0
  me="$(id -u):$(id -g)"
  docker run --rm -v "$W:/w" alpine:latest sh -c 'chown 0:65532 /w/tls && chmod 0750 /w/tls' >/dev/null
  agent render-deploy --env staging > "$T/out" 2>&1 || rc=$?
  docker run --rm -v "$W:/w" alpine:latest sh -c "chown $me /w/tls && chmod 0755 /w/tls" >/dev/null
  [ "$rc" -eq 0 ] || { cat "$T/out" >&2; fail "render-deploy with an unreadable TLS directory"; }
  agent shred-deploy --env staging
}

test_rotate_put_writes_new_engine_values() {
  mkdir -m 0700 "$T/new"
  for f in ari_password ami_password engine_db_password; do gen > "$T/new/$f"; done
  agent rotate-put --env staging --from "$T/new" > "$T/out" 2>&1 || { cat "$T/out" >&2; fail "rotate-put"; }
  assert_eq "$(kv engine/ari password)" "$(cat "$T/new/ari_password")" "engine/ari"
  assert_eq "$(kv engine/ami password)" "$(cat "$T/new/ami_password")" "engine/ami"
  assert_eq "$(kv engine/asterisk_engine password)" "$(cat "$T/new/engine_db_password")" "engine/asterisk_engine"
  for f in "$T"/new/*; do assert_not_contains "$T/out" "$(cat "$f")"; done
  # The deploy's Agent now renders the new values.
  agent render-deploy --env staging >/dev/null 2>&1 || fail "render-deploy after rotation"
  assert_eq "$(cat "$RUN/deploy/secrets/ari_password")" "$(cat "$T/new/ari_password")" "rendered new ari"
  agent shred-deploy --env staging
}

run_test test_migrate_copies_unchanged_and_prints_no_value
run_test test_migrate_again_is_unchanged
run_test test_migrate_refuses_a_conflict_and_writes_nothing
run_test test_migrate_refuses_env_and_files_disagreeing
run_test test_app_secret_id_and_previous_destroyed
run_test test_app_agent_renders_every_file
run_test test_migrate_add_missing_on_already_migrated_stack
run_test test_render_deploy_one_shot
run_test test_render_deploy_fails_on_a_missing_field_and_leaves_nothing
run_test test_render_deploy_with_an_unreadable_tls_dir
run_test test_rotate_put_writes_new_engine_values
run_test test_db_static_end_to_end
finish
