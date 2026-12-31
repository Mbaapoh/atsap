#!/usr/bin/env bash
# K tier (prod-readiness task 1.7, reviews of #21): deploy.sh's step order
# and where it reads host.env, with `docker` and `curl` stubbed (no daemon,
# no network). The real render-engine-conf.sh and render-app-env.sh run;
# set-db-roles.sh is a stand-in that records its turn and checks the
# secrets exist.
#   scripts/server/test/deploy_test.sh
set -euo pipefail
export LC_ALL=C
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
BOOTSTRAP="$ROOT/scripts/server/bootstrap.sh"
TAG=0123456789abcdef0123456789abcdef01234567
# shellcheck source=scripts/server/test/lib.sh
. "$HERE/lib.sh"

# stack <env>: $T/opt/<env> as the deploy bundle leaves it, with stubs in
# $T/bin, and the bootstrap's host.env under $T/etc/<env> (the stand-in for
# /etc/atsapbx). Prints the stack directory.
stack() {
  local env="$1" s="$T/opt/$1"
  mkdir -p "$s/conf.prod" "$s/postgres" "$s/openbao" "$T/bin" "$T/etc/$env" "$T/log/$env" \
    "$T/etc/$env/openbao/tls" "$T/lib/$env/openbao-audit"
  cp "$ROOT/scripts/server/deploy.sh" "$ROOT/deploy/docker-compose.server.yml" "$ROOT/deploy/docker-compose.openbao.yml" "$s/"
  cp "$ROOT/deploy/openbao/openbao.hcl" "$s/openbao/"
  cp "$ROOT"/core/conf.prod/*.conf.tmpl "$s/conf.prod/"
  cp -R "$ROOT/deploy/postgres/init" "$s/postgres/"
  cp "$ROOT/.env.example" "$s/env.example"
  local r
  for r in render-engine-conf render-app-env; do
    # shellcheck disable=SC2016 # $DEPLOY_LOG and $@ expand in the wrapper
    printf '#!/usr/bin/env bash\necho %s >> "$DEPLOY_LOG"\nexec bash "%s" "$@"\n' "$r" "$ROOT/scripts/server/$r.sh" > "$s/$r.sh"
  done
  cat > "$s/set-db-roles.sh" <<'EOF'
#!/usr/bin/env bash
echo set-db-roles >> "$DEPLOY_LOG"
dir=secrets static=0
while [ $# -gt 0 ]; do case "$1" in --secrets) dir="$2"; shift 2 ;; --static-roles) static=1; shift ;; *) shift ;; esac; done
echo "set-db-roles-from $dir" >> "$DEPLOY_LOG"
[ "$static" -eq 0 ] || echo "set-db-roles-static-roles" >> "$DEPLOY_LOG"
files="postgres_password engine_db_password"
[ "$static" -eq 1 ] || files+=" app_db_password worker_db_password"
for f in $files; do
  [ -s "$dir/$f" ] || { echo "set-db-roles: secret $f missing" >&2; exit 1; }
done
EOF
  cat > "$T/bin/docker" <<'EOF'
#!/usr/bin/env bash
echo "docker $*" >> "$DEPLOY_LOG"
case "$*" in
  "network inspect"*) exit 1 ;;
  *" ps -q postgres") echo pgcid ;;
  *" ps -q openbao-agent") echo agentcid ;;
  "cp agentcid:/run/atsapbx/secrets/.ready -")
    tmp="$(mktemp -d)"
    {
      echo "# Rendered by the app's OpenBao Agent: every file above is written."
      for k in app/jwt app/smtp app/google_oidc app/licence app/media_signing engine/ari engine/ami app/database; do
        [ "$k" = "${AGENT_READY_MISSING:-}" ] || echo "# $k 1"
      done
    } > "$tmp/.ready"
    tar -cf - -C "$tmp" .ready
    rm -rf "$tmp"
    ;;
  *" exec -T app "*) echo "Checked 3 extensions"; echo "Repaired 0" ;;
  *" exec -T postgres psql "*) echo "schema 40" ;;
  *" exec -T openbao bao status "*) echo '{"sealed":false}' ;;
esac
exit 0
EOF
  # shellcheck disable=SC2016 # expands in the stub
  printf '#!/usr/bin/env bash\necho "curl $*" >> "$DEPLOY_LOG"\n[ -z "${CURL_FAIL:-}" ] || exit 22\n' > "$T/bin/curl"
  # The deploy's waits (smoke, unseal) need no real time here.
  printf '#!/usr/bin/env bash\nexit 0\n' > "$T/bin/sleep"
  chmod +x "$T/bin/docker" "$T/bin/curl" "$T/bin/sleep"
  OPENBAO="${STACK_OPENBAO:-on}" bash "$BOOTSTRAP" --env "$env" --print-host-env \
    | sed -e "s|^STACK_DIR=.*|STACK_DIR=$s|" -e "s|^ASTERISK_LOG_DIR=.*|ASTERISK_LOG_DIR=$T/log/$env|" \
      -e "s|^OPENBAO_TLS_DIR=.*|OPENBAO_TLS_DIR=$T/etc/$env/openbao/tls|" \
      -e "s|^OPENBAO_AUDIT_DIR=.*|OPENBAO_AUDIT_DIR=$T/lib/$env/openbao-audit|" \
    > "$T/etc/$env/host.env"
  echo "$s"
}

deploy() { # <stack dir> <args...>
  local s="$1"; shift
  DEPLOY_LOG="$T/log.txt" ATSAPBX_ETC_DIR="$T/etc" PATH="$T/bin:$PATH" bash "$s/deploy.sh" "$@"
}

# steps: the deploy's steps in the order they ran, one per line.
steps() {
  awk '
    /^render-engine-conf$/ { print "render-engine-conf"; next }
    /^render-app-env$/ { print "render-app-env"; next }
    /^set-db-roles$/ { print "set-db-roles"; next }
    /^bao-agent / { print $1 "-" $2; next }
    /^docker compose .* up .* openbao$/ { print "up-openbao"; next }
    /^docker compose .* up .* openbao-agent$/ { print "up-openbao-agent"; next }
    /^docker compose .* pull/ { print "pull"; next }
    /^docker compose .* up .* postgres$/ { print "up-postgres"; next }
    /^docker compose .* up / { print "up-all"; next }
    /^docker compose .* exec -T app .*reconcile/ { print "reconcile"; next }
    /^curl .*\/readyz/ { if (!smoke++) print "smoke" }
  ' "$T/log.txt"
}

order_is_render_postgres_roles_up_reconcile_smoke() {
  local s; s="$(stack staging)"
  deploy "$s" --env staging "$TAG" > "$T/out" 2>&1 || { cat "$T/out" >&2; fail "deploy failed"; }
  assert_eq "$(steps | tr '\n' ' ')" \
    "render-engine-conf render-app-env pull up-postgres set-db-roles up-all reconcile smoke " "step order"
  # Nothing but Postgres starts before the role passwords are set.
  assert_eq "$(sed -n '/^set-db-roles$/q;/ up /p' "$T/log.txt" | grep -vc ' postgres$' || true)" 0 \
    "a service other than postgres started before set-db-roles"
  assert_contains "$T/out" "deployed ${TAG} to staging"
}

reads_root_host_env_not_stack_copy() {
  local s; s="$(stack staging)"
  # A host.env in the deploy-owned stack directory must not be read.
  sed 's/^SITE_ADDRESS=.*/SITE_ADDRESS=evil.example/' "$T/etc/staging/host.env" > "$s/host.env"
  deploy "$s" --env staging "$TAG" > "$T/out" 2>&1 || { cat "$T/out" >&2; fail "deploy failed"; }
  assert_not_contains "$T/log.txt" evil.example
  assert_contains "$T/log.txt" "--env-file $T/etc/staging/host.env"
  assert_eq "$(grep '^docker compose' "$T/log.txt" | grep -vc -- "--env-file $T/etc/staging/host.env" || true)" 0 \
    "every compose call uses the root-owned host.env"
}

finds_host_env_without_env_flag() {
  local s; s="$(stack production)"
  stack staging >/dev/null
  deploy "$s" "$TAG" > "$T/out" 2>&1 || { cat "$T/out" >&2; fail "deploy failed"; }
  assert_contains "$T/out" "== production: atsapbx-prod"
  assert_contains "$T/log.txt" "--env-file $T/etc/production/host.env"
}

legacy_host_env_warns() {
  local s; s="$(stack staging)"
  mv "$T/etc/staging/host.env" "$s/host.env"
  deploy "$s" --env staging "$TAG" > "$T/out" 2>&1 || { cat "$T/out" >&2; fail "deploy failed"; }
  assert_contains "$T/out" "WARNING: host.env is still in the stack directory"
}

refuses_without_host_env() {
  local s; s="$(stack staging)"
  rm "$T/etc/staging/host.env"
  if deploy "$s" --env staging "$TAG" > "$T/out" 2>&1; then fail "deployed without host.env"; fi
  assert_contains "$T/out" "host.env missing"
  [ ! -f "$T/log.txt" ] || assert_eq "$(grep -c '^docker' "$T/log.txt" || true)" 0 "docker ran"
}

refuses_env_mismatch() {
  local s; s="$(stack staging)"
  mkdir -p "$T/etc/production"
  cp "$T/etc/staging/host.env" "$T/etc/production/host.env"
  if deploy "$s" --env production "$TAG" > "$T/out" 2>&1; then fail "deployed staging as production"; fi
  assert_contains "$T/out" "refused"
}

app_gets_app_env_without_superuser_password() {
  local s; s="$(stack staging)"
  deploy "$s" --env staging "$TAG" > "$T/out" 2>&1 || { cat "$T/out" >&2; fail "deploy failed"; }
  [ -f "$s/app.env" ] || fail "app.env not written"
  assert_eq "$(mode_of "$s/app.env")" 600 "app.env mode"
  assert_eq "$(grep -c '^POSTGRES_' "$s/app.env" || true)" 0 "POSTGRES_ keys in app.env"
  assert_not_contains "$s/app.env" "$(cat "$s/secrets/postgres_password")"
  assert_contains "$s/.env" "POSTGRES_PASSWORD=$(cat "$s/secrets/postgres_password")"
  assert_not_contains "$s/.env" "ccccccccccccccccccccccccccccccccccccccccccccccccccccccccdddddddd"
  assert_not_contains "$s/app.env" "ccccccccccccccccccccccccccccccccccccccccccccccccccccccccdddddddd"
  grep -qE '^ATSAPBX_MEDIA_SIGNING_KEY=[0-9a-f]{64}$' "$s/.env" || fail "first deploy did not generate ATSAPBX_MEDIA_SIGNING_KEY"
}

backfills_missing_or_dev_media_signing_key() {
  local s; s="$(stack staging)"
  deploy "$s" --env staging "$TAG" > "$T/out" 2>&1 || { cat "$T/out" >&2; fail "first deploy failed"; }
  # Existing stack missing ATSAPBX_MEDIA_SIGNING_KEY gets one back-filled.
  sed -i '/^ATSAPBX_MEDIA_SIGNING_KEY=/d' "$s/.env"
  deploy "$s" --env staging "$TAG" > "$T/out" 2>&1 || { cat "$T/out" >&2; fail "backfill deploy failed"; }
  grep -qE '^ATSAPBX_MEDIA_SIGNING_KEY=[0-9a-f]{64}$' "$s/.env" || fail "missing ATSAPBX_MEDIA_SIGNING_KEY not back-filled"
  # Existing stack holding the public dev literal gets a fresh random key.
  sed -i 's/^ATSAPBX_MEDIA_SIGNING_KEY=.*/ATSAPBX_MEDIA_SIGNING_KEY=ccccccccccccccccccccccccccccccccccccccccccccccccccccccccdddddddd/' "$s/.env"
  deploy "$s" --env staging "$TAG" > "$T/out" 2>&1 || { cat "$T/out" >&2; fail "replace-dev-key deploy failed"; }
  assert_not_contains "$s/.env" "ccccccccccccccccccccccccccccccccccccccccccccccccccccccccdddddddd"
  grep -qE '^ATSAPBX_MEDIA_SIGNING_KEY=[0-9a-f]{64}$' "$s/.env" || fail "dev literal ATSAPBX_MEDIA_SIGNING_KEY not replaced"
}

bootstrap_host_env_outside_stack_dir() {
  local e p dir
  for e in staging production; do
    p="$(bash "$BOOTSTRAP" --env "$e" --print-host-env-path)"
    assert_eq "$p" "/etc/atsapbx/$e/host.env" "$e host.env path"
    dir="$(bash "$BOOTSTRAP" --env "$e" --print-host-env | sed -n 's/^STACK_DIR=//p')"
    case "$p" in "$dir"/*) fail "$e host.env is inside the deploy-owned $dir" ;; esac
  done
}

# Task 2.2: before anything restarts, the deploy refuses a host whose
# bootstrap has not created OpenBao's TLS and audit directories.
refuses_without_openbao_host_side() {
  local s; s="$(stack staging)"
  rm -r "$T/lib/staging/openbao-audit"
  if deploy "$s" --env staging "$TAG" > "$T/out" 2>&1; then fail "deployed without the audit directory"; fi
  assert_contains "$T/out" "refused: OPENBAO_AUDIT_DIR"
  assert_eq "$(cat "$T/log.txt" 2>/dev/null | grep -c '^docker compose' || true)" 0 "compose ran"
}

# Task 2.4/2.5: a stack migrated to OpenBao. migrated <env>: a stack that
# had one slice-1 deploy, then bao-migrate-secrets.sh (the marker); the
# bundle's OpenBao files; bao-agent.sh as a stand-in that records its turn
# and renders the KV values (here: the slice-1 files) into the run dir.
migrated() {
  local env="$1" s
  s="$(stack "$env")"
  deploy "$s" --env "$env" "$TAG" >/dev/null 2>&1 || fail "the slice-1 deploy failed"
  : > "$T/log.txt"
  cp -R "$s/secrets" "$T/kv"
  echo kv > "$T/kv/db_source"
  echo "migrated 2026-12-28T00:00:00Z" > "$T/etc/$env/openbao-migrated"
  mkdir -p "$T/run/$env" "$s/openbao/agent"
  cp "$ROOT/deploy/docker-compose.openbao-agent.yml" "$s/"
  cp "$ROOT"/deploy/openbao/agent/*.hcl "$s/openbao/agent/"
  cat > "$s/bao-agent.sh" <<STUB
#!/usr/bin/env bash
echo "bao-agent \$1" >> "\$DEPLOY_LOG"
run="\$ATSAPBX_RUN_DIR"
case "\$1" in
  render-deploy) mkdir -p "\$run/deploy/secrets"; cp "$T"/kv/* "\$run/deploy/secrets/"; echo "\$run/deploy/secrets" ;;
  app-secret-id) mkdir -p "\$run/app-agent"; echo sid > "\$run/app-agent/secret_id" ;;
  shred-deploy) rm -rf "\$run/deploy" ;;
esac
STUB
  echo "$s"
}
odeploy() { # <stack dir> <args...>
  local s="$1"; shift
  DEPLOY_LOG="$T/log.txt" ATSAPBX_ETC_DIR="$T/etc" ATSAPBX_RUN_DIR="$T/run/staging" PATH="$T/bin:$PATH" bash "$s/deploy.sh" "$@"
}

openbao_order_and_shred_after_ready() {
  local s; s="$(migrated staging)"
  odeploy "$s" --env staging "$TAG" > "$T/out" 2>&1 || { cat "$T/out" >&2; fail "deploy failed"; }
  assert_eq "$(steps | tr '\n' ' ')" \
    "up-openbao bao-agent-render-deploy render-engine-conf bao-agent-app-secret-id render-app-env up-openbao-agent pull up-postgres set-db-roles up-all reconcile smoke render-app-env bao-agent-shred-deploy " "step order"
  assert_contains "$T/out" "secrets from OpenBao"
  assert_contains "$T/log.txt" "set-db-roles-from $T/run/staging/deploy/secrets"
  # Every compose call carries the Agent overlay.
  assert_eq "$(grep '^docker compose' "$T/log.txt" | grep -vc -- '-f docker-compose.openbao-agent.yml' || true)" 0 "overlay on every call"
  # Engine configuration on the run directory (tmpfs), from the Agent's values.
  assert_contains "$T/run/staging/engine-conf/ari.conf" "password = $(cat "$T/kv/ari_password")"
  # Ready: the plain copies are gone.
  [ ! -e "$s/secrets" ] || fail "secrets/ not shredded"
  [ ! -e "$s/engine-conf" ] || fail "engine-conf/ not shredded"
  local k f
  for k in ARI_PASSWORD AMI_PASSWORD POSTGRES_PASSWORD ATSAPBX_JWT_KEY ATSAPBX_MEDIA_SIGNING_KEY; do
    ! grep -q "^$k=" "$s/.env" || fail ".env still has $k"
    ! grep -q "^$k=" "$s/app.env" || fail "app.env still has $k"
  done
  for f in "$T"/kv/*; do
    assert_not_contains "$s/.env" "$(cat "$f")"
    assert_not_contains "$s/app.env" "$(cat "$f")"
  done
  [ ! -e "$T/run/staging/deploy" ] || fail "the deploy's rendered values were left on the run directory"
}

openbao_keeps_plain_files_when_not_ready() {
  local s; s="$(migrated staging)"
  if CURL_FAIL=1 odeploy "$s" --env staging "$TAG" > "$T/out" 2>&1; then fail "deployed while /readyz failed"; fi
  [ -d "$s/secrets" ] || fail "secrets/ shredded although the app never became ready"
  assert_contains "$s/.env" "ARI_PASSWORD=$(cat "$T/kv/ari_password")"
  assert_contains "$T/log.txt" "bao-agent shred-deploy"
  [ ! -e "$T/run/staging/deploy" ] || fail "the deploy's rendered values were left on the run directory"
}

# Task 2.6: once the static roles own the app roles' passwords, the deploy's
# Agent renders db_source=static and empty app role files, and the
# privileged stage is told to leave those roles alone.
openbao_static_roles_left_to_openbao() {
  local s; s="$(migrated staging)"
  odeploy "$s" --env staging "$TAG" >/dev/null 2>&1 || fail "first OpenBao deploy"
  assert_not_contains "$T/log.txt" "set-db-roles-static-roles"
  echo static > "$T/kv/db_source"; : > "$T/kv/app_db_password"; : > "$T/kv/worker_db_password"
  : > "$T/log.txt"
  odeploy "$s" --env staging "$TAG" > "$T/out" 2>&1 || { cat "$T/out" >&2; fail "deploy with static roles"; }
  assert_contains "$T/log.txt" "set-db-roles-static-roles"
}

openbao_second_deploy_needs_no_plain_file() {
  local s; s="$(migrated staging)"
  odeploy "$s" --env staging "$TAG" >/dev/null 2>&1 || fail "first OpenBao deploy"
  : > "$T/log.txt"
  odeploy "$s" --env staging "$TAG" > "$T/out" 2>&1 || { cat "$T/out" >&2; fail "second OpenBao deploy"; }
  [ ! -e "$s/secrets" ] || fail "secrets/ came back"
  assert_not_contains "$T/out" "generated secret"
}

refuses_shredded_stack_without_marker() {
  local s; s="$(migrated staging)"
  odeploy "$s" --env staging "$TAG" >/dev/null 2>&1 || fail "OpenBao deploy"
  rm "$T/etc/staging/openbao-migrated"
  : > "$T/log.txt"
  if odeploy "$s" --env staging "$TAG" > "$T/out" 2>&1; then fail "deployed a shredded stack in file mode"; fi
  assert_contains "$T/out" "openbao-migrated is missing"
  [ ! -e "$s/secrets" ] || fail "new secrets were generated"
}

# Task 2.10 (D-110): OpenBao on adds its overlay to every compose call; off
# leaves it out, needs no OpenBao host side, and still deploys.
openbao_overlay_per_mode() {
  local s; s="$(stack staging)"
  deploy "$s" --env staging "$TAG" > "$T/out" 2>&1 || { cat "$T/out" >&2; fail "deploy failed"; }
  assert_eq "$(grep '^docker compose' "$T/log.txt" | grep -vc -- '-f docker-compose.openbao.yml' || true)" 0 "overlay on every call (on)"
}
openbao_off_deploys_without_openbao() {
  local s; s="$(STACK_OPENBAO=off stack production)"
  rm -r "$T/etc/production/openbao" "$T/lib/production/openbao-audit"
  rm "$s/docker-compose.openbao.yml" "$s/openbao/openbao.hcl"
  deploy "$s" --env production "$TAG" > "$T/out" 2>&1 || { cat "$T/out" >&2; fail "deploy failed"; }
  assert_eq "$(grep '^docker compose' "$T/log.txt" | grep -c -- 'openbao' || true)" 0 "no OpenBao file or service (off)"
  assert_eq "$(steps | tr '\n' ' ')" "render-engine-conf render-app-env pull up-postgres set-db-roles up-all reconcile smoke " "step order (off)"
}
refuses_off_on_a_migrated_stack() {
  local s; s="$(migrated staging)"
  sed -i 's/^OPENBAO=on$/OPENBAO=off/' "$T/etc/staging/host.env"
  if odeploy "$s" --env staging "$TAG" > "$T/out" 2>&1; then fail "deployed OPENBAO=off on a migrated stack"; fi
  assert_contains "$T/out" "turning it off would leave the stack without its secrets"
  assert_eq "$(grep -c '^docker compose .* up' "$T/log.txt" || true)" 0 "compose up ran"
}
refuses_bad_openbao_value() {
  local s; s="$(stack staging)"
  sed -i 's/^OPENBAO=on$/OPENBAO=maybe/' "$T/etc/staging/host.env"
  if deploy "$s" --env staging "$TAG" > "$T/out" 2>&1; then fail "deployed with OPENBAO=maybe"; fi
  assert_contains "$T/out" "OPENBAO must be on or off"
}
# The OpenBao owner scripts refuse a stack whose host.env says OPENBAO=off,
# before touching anything (no root or docker needed to get there).
openbao_scripts_refuse_when_off() {
  mkdir -p "$T/etc/production"
  printf '%s\n' ATSAPBX_ENV=production COMPOSE_PROJECT_NAME=atsapbx-prod STACK_DIR=/nonexistent OPENBAO=off \
    > "$T/etc/production/host.env"
  local f args
  for f in bao-migrate-secrets bao-init bao-configure bao-db-static; do
    args=(--env production); [ "$f" != bao-db-static ] || args=(--prepare --env production)
    # The K-test overrides must not skip the refusal either.
    if BAO_CONTAINER=x BAO_UNSEAL_KEY_FILE=/x BAO_SECRETS_CIDR=10.0.0.0/24 BAO_ISSUER_TOKEN_FILE=/x BAO_STACK_DIR=/x \
      ATSAPBX_ETC_DIR="$T/etc" PATH="$T/bin:$PATH" bash "$ROOT/scripts/server/$f.sh" "${args[@]}" </dev/null > "$T/out" 2>&1; then
      fail "$f ran with OPENBAO=off"
    fi
    assert_contains "$T/out" "refused: OpenBao is off for this stack"
  done
}

openbao_preflight_recreates_agent_and_refuses_missing_entry() {
  local s; s="$(migrated staging)"
  local want_sha
  want_sha="$(sha256sum "$s/openbao/agent/app.hcl" | awk '{print $1}')"
  # Missing entry in .ready fails BEFORE pull, set-db-roles, or replacing app.
  if AGENT_READY_MISSING=app/media_signing odeploy "$s" --env staging "$TAG" > "$T/out" 2>&1; then
    fail "deployed while openbao-agent .ready lacked app/media_signing"
  fi
  assert_contains "$T/out" "bao-migrate-secrets.sh --env staging --add-missing"
  assert_contains "$T/log.txt" "up -d --no-deps --wait --wait-timeout 120 openbao-agent"
  assert_not_contains "$T/log.txt" "set-db-roles"
  assert_eq "$(grep -c '^docker compose .* up -d --remove-orphans' "$T/log.txt" || true)" 0 "full up ran despite failed agent preflight"
  # Compose overlay carries the app.hcl hash label so template changes recreate the Agent.
  # shellcheck disable=SC2016
  assert_contains "$s/docker-compose.openbao-agent.yml" 'atsapbx.agent-config-sha: "${APP_AGENT_SHA:-}"'
  # With all entries present, deploy succeeds and passes the expected sha label value.
  : > "$T/log.txt"
  odeploy "$s" --env staging "$TAG" > "$T/out" 2>&1 || { cat "$T/out" >&2; fail "deploy with complete .ready failed"; }
  grep -q 'openbao-agent$' "$T/log.txt" || fail "openbao-agent was not started/recreated in preflight"
  # Also verify docker compose config renders the hash label when docker compose is available.
  if command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1; then
    local rendered
    rendered="$(APP_AGENT_SHA="$want_sha" OPENBAO_RUN_DIR="$T/run/staging" ENGINE_CONF_DIR="$T/run/staging/engine-conf" \
      ENGINE_CONF_GID=1001 IMAGE_TAG="$TAG" \
      docker compose -f "$s/docker-compose.server.yml" -f "$s/docker-compose.openbao.yml" -f "$s/docker-compose.openbao-agent.yml" \
      --env-file "$s/.env" --env-file "$T/etc/staging/host.env" config --format json 2>/dev/null || true)"
    [ -z "$rendered" ] || assert_contains <(printf '%s' "$rendered") "$want_sha"
  fi
}

for t in order_is_render_postgres_roles_up_reconcile_smoke reads_root_host_env_not_stack_copy \
  finds_host_env_without_env_flag legacy_host_env_warns refuses_without_host_env refuses_env_mismatch \
  app_gets_app_env_without_superuser_password backfills_missing_or_dev_media_signing_key bootstrap_host_env_outside_stack_dir \
  refuses_without_openbao_host_side openbao_order_and_shred_after_ready openbao_keeps_plain_files_when_not_ready \
  openbao_second_deploy_needs_no_plain_file openbao_static_roles_left_to_openbao refuses_shredded_stack_without_marker \
  openbao_preflight_recreates_agent_and_refuses_missing_entry \
  openbao_overlay_per_mode openbao_off_deploys_without_openbao refuses_off_on_a_migrated_stack refuses_bad_openbao_value \
  openbao_scripts_refuse_when_off; do
  run_test "$t"
done
finish
