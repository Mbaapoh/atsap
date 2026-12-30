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

# Task 1.7 (review of #21): the app container gets app.env, which is .env
# without the Postgres superuser's settings (compose still interpolates
# POSTGRES_PASSWORD from .env for the postgres service only).
app_env_has_no_superuser_password() {
  secrets; legacy_env
  run >/dev/null
  [ -f "$T/app.env" ] || fail "app.env not written"
  assert_eq "$(mode_of "$T/app.env")" 600 "app.env mode"
  assert_not_contains "$T/app.env" "$(s postgres_password)"
  assert_eq "$(grep -c '^POSTGRES_' "$T/app.env")" 0 "no POSTGRES_ key in app.env"
  grep -v '^POSTGRES_' "$T/.env" > "$T/want"
  cmp -s "$T/want" "$T/app.env" || fail "app.env is not .env without its POSTGRES_ lines"
  grep -q "^DATABASE_URL=postgres://atsapbx_app:$(s app_db_password)@" "$T/app.env" || fail "app.env lacks DATABASE_URL"
  assert_eq "$(grep '^ATSAPBX_JWT_KEY=' "$T/app.env")" ATSAPBX_JWT_KEY=0123abcd
}

app_env_rerun_identical_and_follows_rotation() {
  secrets; legacy_env
  run >/dev/null
  local ino; ino="$(stat -c %i "$T/app.env")"
  run >/dev/null
  assert_eq "$(stat -c %i "$T/app.env")" "$ino" "app.env not rewritten on a re-run"
  rm "$T/secrets/app_db_password"; secrets
  run >/dev/null
  grep -q "^DATABASE_URL=postgres://atsapbx_app:$(s app_db_password)@" "$T/app.env" || fail "app.env did not follow the rotation"
}

app_env_untouched_on_refusal() {
  secrets; legacy_env
  run >/dev/null
  cp "$T/app.env" "$T/before"
  echo 'ATSAPBX_SMTP_PASSWORD=devpassword123' >> "$T/.env"
  if run 2>/dev/null; then fail "succeeded with a dev password left"; fi
  cmp -s "$T/before" "$T/app.env" || fail "app.env changed on refusal"
}

# Task 2.4: a stack on OpenBao. app.env carries no secret (the app's Agent
# renders them for *_FILE) and passwordless database URLs; .env keeps its
# lines until --strip-secrets, which also drops the superuser's password.
openbao_env() {
  secrets; legacy_env
  run >/dev/null
  {
    echo 'ATSAPBX_SMTP_USER=mailer'
    echo 'ATSAPBX_SMTP_PASSWORD=smtp-secret-value'
    echo 'GOOGLE_OIDC_CLIENT_ID=client.apps.googleusercontent.com'
    echo 'GOOGLE_OIDC_CLIENT_SECRET=google-secret-value'
    echo 'ATSAPBX_LICENSE_TOKEN=licence-secret-value'
    echo 'ATSAPBX_JWT_PREVIOUS_KEYS=old-jwt-key'
  } >> "$T/.env"
}
SECRET_KEYS=(ARI_PASSWORD AMI_PASSWORD ATSAPBX_JWT_KEY ATSAPBX_JWT_PREVIOUS_KEYS ATSAPBX_MEDIA_SIGNING_KEY ATSAPBX_SMTP_USER
  ATSAPBX_SMTP_PASSWORD GOOGLE_OIDC_CLIENT_SECRET ATSAPBX_LICENSE_TOKEN)
appval() { grep "^$1=" "$T/app.env" | cut -d= -f2-; }

openbao_app_env_has_no_secret() {
  openbao_env
  cp "$T/.env" "$T/env.before"
  bash "$RENDER_ENV" --openbao --env-file "$T/.env" >/dev/null
  local k f
  for k in "${SECRET_KEYS[@]}" POSTGRES_PASSWORD; do
    ! grep -q "^$k=" "$T/app.env" || fail "app.env still has $k"
  done
  for f in "${SECRET_FILES[@]}"; do assert_not_contains "$T/app.env" "$(s "$f")"; done
  assert_not_contains "$T/app.env" 0123abcd
  assert_eq "$(appval DATABASE_URL)" "postgres://atsapbx_app@postgres:5432/atsapbx?sslmode=disable"
  assert_eq "$(appval DATABASE_WORKER_URL)" "postgres://atsap_outbox_worker@postgres:5432/atsapbx?sslmode=disable"
  assert_eq "$(appval ARI_USERNAME)" voipapp
  assert_eq "$(appval GOOGLE_OIDC_CLIENT_ID)" client.apps.googleusercontent.com "non-secret kept"
  assert_eq "$(mode_of "$T/app.env")" 600 "app.env mode"
  cmp -s "$T/env.before" "$T/.env" || fail ".env changed without --strip-secrets"
}

openbao_strip_secrets_rewrites_env() {
  openbao_env
  bash "$RENDER_ENV" --openbao --strip-secrets --env-file "$T/.env" >/dev/null
  local k f
  for k in "${SECRET_KEYS[@]}" POSTGRES_PASSWORD; do
    ! grep -q "^$k=" "$T/.env" || fail ".env still has $k"
  done
  for f in "${SECRET_FILES[@]}"; do assert_not_contains "$T/.env" "$(s "$f")"; done
  assert_eq "$(val POSTGRES_USER)" "$(grep '^POSTGRES_USER=' "$ROOT/.env.example" | cut -d= -f2-)" "POSTGRES_USER kept"
  assert_eq "$(val DATABASE_URL)" "postgres://atsapbx_app@postgres:5432/atsapbx?sslmode=disable"
  assert_eq "$(val ATSAPBX_LICENCE_TOKEN)" keep-me "unrelated line kept"
  # Idempotent.
  cp "$T/.env" "$T/e1"; cp "$T/app.env" "$T/a1"
  bash "$RENDER_ENV" --openbao --strip-secrets --env-file "$T/.env" >/dev/null
  cmp -s "$T/e1" "$T/.env" || fail "second strip changed .env"
  cmp -s "$T/a1" "$T/app.env" || fail "second strip changed app.env"
}

openbao_refuses_mixed_arguments() {
  secrets; legacy_env
  if bash "$RENDER_ENV" --openbao --secrets "$T/secrets" --env-file "$T/.env" 2>"$T/err"; then fail "--openbao with --secrets accepted"; fi
  if bash "$RENDER_ENV" --strip-secrets --secrets "$T/secrets" --env-file "$T/.env" 2>"$T/err"; then fail "--strip-secrets without --openbao accepted"; fi
  assert_contains "$T/err" "--strip-secrets needs --openbao"
}

for t in rewrites_legacy_env_from_secrets keeps_other_lines appends_missing_and_dedupes \
  second_run_is_identical follows_a_rotated_secret refuses_missing_secret_untouched \
  refuses_leftover_devpassword_untouched app_env_has_no_superuser_password \
  app_env_rerun_identical_and_follows_rotation app_env_untouched_on_refusal \
  openbao_app_env_has_no_secret openbao_strip_secrets_rewrites_env openbao_refuses_mixed_arguments; do
  run_test "$t"
done
finish
