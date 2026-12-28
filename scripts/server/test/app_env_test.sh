#!/usr/bin/env bash
# K tier (prod-readiness task 1.3, design D3): render-app-env.sh writes the
# app's credentials into .env from the host secrets. Hermetic: bash, awk,
# openssl and coreutils only.
#   scripts/server/test/app_env_test.sh
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
RENDER_ENV="$ROOT/scripts/server/render-app-env.sh"
# shellcheck source=scripts/server/test/lib.sh
. "$HERE/lib.sh"

SECRET_FILES=(ari_password ami_password engine_db_password postgres_password app_db_password worker_db_password)

# secrets: a secrets directory in $T/secrets like render-engine-conf.sh's.
secrets() {
  install -d -m 0700 "$T/secrets"
  local f
  for f in "${SECRET_FILES[@]}"; do
    (umask 077; openssl rand -base64 32 | tr '+/' '-_' | tr -d '=\n' > "$T/secrets/$f")
  done
}

# legacy_env: the .env a stack deployed before 1.3 has (the example, with a
# random JWT key and a licence token added by hand).
legacy_env() {
  cp "$ROOT/.env.example" "$T/.env"
  sed -i "s/^ATSAPBX_JWT_KEY=.*/ATSAPBX_JWT_KEY=0123abcd/" "$T/.env"
  echo 'ATSAPBX_LICENCE_TOKEN=keep-me' >> "$T/.env"
  chmod 0644 "$T/.env"
}

run() { bash "$RENDER_ENV" --secrets "$T/secrets" --env-file "$T/.env"; }
val() { grep "^$1=" "$T/.env" | cut -d= -f2-; }
s() { cat "$T/secrets/$1"; }

rewrites_legacy_env_from_secrets() {
  secrets; legacy_env
  run >/dev/null
  assert_not_contains "$T/.env" devpassword
  assert_eq "$(val ARI_USERNAME)" voipapp
  assert_eq "$(val ARI_PASSWORD)" "$(s ari_password)"
  assert_eq "$(val AMI_USERNAME)" voipapp
  assert_eq "$(val AMI_PASSWORD)" "$(s ami_password)"
  assert_eq "$(val POSTGRES_PASSWORD)" "$(s postgres_password)"
  assert_eq "$(val DATABASE_URL)" "postgres://atsapbx_app:$(s app_db_password)@postgres:5432/atsapbx?sslmode=disable"
  assert_eq "$(val DATABASE_WORKER_URL)" "postgres://atsap_outbox_worker:$(s worker_db_password)@postgres:5432/atsapbx?sslmode=disable"
  assert_eq "$(mode_of "$T/.env")" 600 ".env mode"
}

keeps_other_lines() {
  secrets; legacy_env
  grep -v -E '^(ARI_|AMI_|DATABASE_URL|DATABASE_WORKER_URL|POSTGRES_PASSWORD)' "$T/.env" > "$T/before"
  run >/dev/null
  grep -v -E '^(ARI_|AMI_|DATABASE_URL|DATABASE_WORKER_URL|POSTGRES_PASSWORD)' "$T/.env" > "$T/after"
  # ARI_URL and AMI_ADDR are filtered out above with the credentials; check them directly.
  diff "$T/before" "$T/after" || fail "other lines changed"
  assert_eq "$(val ATSAPBX_JWT_KEY)" 0123abcd
  assert_eq "$(val ATSAPBX_LICENCE_TOKEN)" keep-me
  assert_eq "$(val ARI_URL)" http://asterisk:8088/ari
  assert_eq "$(val AMI_ADDR)" asterisk:5038
}

appends_missing_and_dedupes() {
  secrets
  printf '%s\n' 'POSTGRES_USER=asterisk' 'ARI_PASSWORD=old1' 'ARI_PASSWORD=old2' > "$T/.env"
  run >/dev/null
  assert_eq "$(grep -c '^ARI_PASSWORD=' "$T/.env")" 1 "one ARI_PASSWORD line"
  assert_eq "$(grep -c '^DATABASE_URL=' "$T/.env")" 1 "DATABASE_URL appended"
  assert_eq "$(val POSTGRES_USER)" asterisk
}

second_run_is_identical() {
  secrets; legacy_env
  run >/dev/null
  cp "$T/.env" "$T/first"
  local ino; ino="$(stat -c %i "$T/.env")"
  run > "$T/out"
  cmp -s "$T/first" "$T/.env" || fail ".env changed on a re-run"
  assert_eq "$(stat -c %i "$T/.env")" "$ino" "not rewritten on a re-run"
  assert_contains "$T/out" unchanged
}

follows_a_rotated_secret() {
  secrets; legacy_env
  run >/dev/null
  rm "$T/secrets/ami_password"; secrets
  run >/dev/null
  assert_eq "$(val AMI_PASSWORD)" "$(s ami_password)"
}

refuses_missing_secret_untouched() {
  secrets; legacy_env
  rm "$T/secrets/worker_db_password"
  cp "$T/.env" "$T/before"
  if run 2>"$T/err"; then fail "succeeded without a secret"; fi
  assert_contains "$T/err" worker_db_password
  cmp -s "$T/before" "$T/.env" || fail ".env changed on refusal"
}

refuses_leftover_devpassword_untouched() {
  secrets; legacy_env
  echo 'ATSAPBX_SMTP_PASSWORD=devpassword123' >> "$T/.env"
  cp "$T/.env" "$T/before"
  if run 2>"$T/err"; then fail "succeeded with a dev password left"; fi
  assert_contains "$T/err" ATSAPBX_SMTP_PASSWORD
  assert_not_contains "$T/err" "$(s ari_password)"
  cmp -s "$T/before" "$T/.env" || fail ".env changed on refusal"
  [ -z "$(find "$T" -maxdepth 1 -name '.env.*')" ] || fail "temporary file left behind"
}

for t in rewrites_legacy_env_from_secrets keeps_other_lines appends_missing_and_dedupes \
  second_run_is_identical follows_a_rotated_secret refuses_missing_secret_untouched \
  refuses_leftover_devpassword_untouched; do
  run_test "$t"
done
finish
