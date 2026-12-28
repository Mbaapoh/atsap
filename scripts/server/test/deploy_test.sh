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
  cp "$ROOT/scripts/server/deploy.sh" "$ROOT/deploy/docker-compose.server.yml" "$s/"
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
for f in postgres_password engine_db_password app_db_password worker_db_password; do
  [ -s secrets/$f ] || { echo "set-db-roles: secret $f missing" >&2; exit 1; }
done
EOF
  cat > "$T/bin/docker" <<'EOF'
#!/usr/bin/env bash
echo "docker $*" >> "$DEPLOY_LOG"
case "$*" in
  "network inspect"*) exit 1 ;;
  *" ps -q postgres") echo pgcid ;;
  *" exec -T app "*) echo "Checked 3 extensions"; echo "Repaired 0" ;;
  *" exec -T postgres psql "*) echo "schema 40" ;;
esac
exit 0
EOF
  # shellcheck disable=SC2016 # expands in the stub
  printf '#!/usr/bin/env bash\necho "curl $*" >> "$DEPLOY_LOG"\n' > "$T/bin/curl"
  chmod +x "$T/bin/docker" "$T/bin/curl"
  bash "$BOOTSTRAP" --env "$env" --print-host-env \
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

for t in order_is_render_postgres_roles_up_reconcile_smoke reads_root_host_env_not_stack_copy \
  finds_host_env_without_env_flag legacy_host_env_warns refuses_without_host_env refuses_env_mismatch \
  app_gets_app_env_without_superuser_password bootstrap_host_env_outside_stack_dir \
  refuses_without_openbao_host_side; do
  run_test "$t"
done
finish
