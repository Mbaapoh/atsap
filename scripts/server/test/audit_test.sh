#!/usr/bin/env bash
# K tier (prod-readiness task 1.7): audit.sh's decision logic, with a stubbed
# `docker` (no Docker needed).
#
#   scripts/server/test/audit_test.sh
set -euo pipefail
export LC_ALL=C
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
AUDIT="$HERE/../audit.sh"
# shellcheck source=scripts/server/test/lib.sh
. "$HERE/lib.sh"

SECRET_VALUE="s3cr3t-value-that-must-never-print-0123456789"
DEV_VALUE="devpassword"

# setup: a clean host under $T; the stub reads $T/ct.env and $T/ct.ports.
setup() {
  local me; me="$(id -un)"
  mkdir -p "$T/etc/staging" "$T/stack/engine-conf" "$T/stack/secrets" "$T/bin"
  printf 'ATSAPBX_ENV=staging\nCOMPOSE_PROJECT_NAME=atsapbx\nSTACK_DIR=%s\n' "$T/stack" > "$T/etc/staging/host.env"
  echo "X=1" > "$T/stack/.env"; echo "X=1" > "$T/stack/app.env"
  echo "password=$SECRET_VALUE" > "$T/stack/engine-conf/ari.conf"
  chmod 700 "$T/stack/secrets"
  echo "$SECRET_VALUE" > "$T/stack/secrets/ari_password"; chmod 600 "$T/stack/secrets/ari_password"
  echo "PATH_X=1" > "$T/ct.env"; : > "$T/ct.ports"
  cat > "$T/bin/docker" <<'STUB'
#!/usr/bin/env bash
case "$1" in
  ps) echo c1 ;;
  inspect)
    case "$*" in
      *.Name*) echo /atsapbx-app-1 ;;
      *Config.Env*) cat "$T/ct.env" ;;
      *PortBindings*) cat "$T/ct.ports" ;;
    esac ;;
esac
STUB
  chmod +x "$T/bin/docker"
  echo "$me" > "$T/me"
}
run_audit() {
  PATH="$T/bin:$PATH" ATSAPBX_ETC_DIR="$T/etc" ATSAPBX_AUDIT_ROOT_USER="$(cat "$T/me")" \
    bash "$AUDIT" --env staging --deploy-user "$(cat "$T/me")" >"$T/out" 2>&1
}
expect_fail() { # <substring in output>
  ! run_audit || fail "audit passed, expected failure"
  assert_contains "$T/out" "$1"
  assert_not_contains "$T/out" "$SECRET_VALUE"
  assert_not_contains "$T/out" "$DEV_VALUE="
}

t_clean() { setup; run_audit || { cat "$T/out"; fail "clean host failed"; }; }
t_container_env() {
  setup; echo "POSTGRES_PASSWORD=$DEV_VALUE" > "$T/ct.env"
  expect_fail "container atsapbx-app-1"
}
t_env_file() { setup; echo "DB=$DEV_VALUE" >> "$T/stack/app.env"; expect_fail "$T/stack/app.env"; }
t_engine_conf() { setup; echo "secret=$DEV_VALUE" >> "$T/stack/engine-conf/ari.conf"; expect_fail "engine-conf/ari.conf"; }
t_secret_mode() { setup; chmod 640 "$T/stack/secrets/ari_password"; expect_fail "ari_password is not 0600"; }
t_secret_owner() {
  setup
  ! PATH="$T/bin:$PATH" ATSAPBX_ETC_DIR="$T/etc" ATSAPBX_AUDIT_ROOT_USER="$(cat "$T/me")" \
    bash "$AUDIT" --env staging --deploy-user nobody-else >"$T/out" 2>&1 || fail "wrong owner passed"
  assert_contains "$T/out" "not owned by nobody-else"
}
t_host_env_owner() {
  setup
  ! PATH="$T/bin:$PATH" ATSAPBX_ETC_DIR="$T/etc" ATSAPBX_AUDIT_ROOT_USER=not-the-owner \
    bash "$AUDIT" --env staging --deploy-user "$(cat "$T/me")" >"$T/out" 2>&1 || fail "host.env owner passed"
  assert_contains "$T/out" "host.env is not owned by"
}
t_port_published() {
  setup; printf '5038/tcp 0.0.0.0\n' > "$T/ct.ports"
  expect_fail "publishes internal port 5038/tcp"
}
t_port_loopback_ok() { setup; printf '8088/tcp 127.0.0.1\n5060/udp 0.0.0.0\n' > "$T/ct.ports"; run_audit || fail "loopback/SIP flagged"; }

# Task 2.4: a stack on OpenBao (the marker): no_plain_secrets_on_disk.
osetup() {
  setup
  echo "migrated" > "$T/etc/staging/openbao-migrated"
  rm -rf "$T/stack/secrets"
  mkdir -p "$T/run/engine-conf"
  mv "$T/stack/engine-conf/ari.conf" "$T/run/engine-conf/"
  rmdir "$T/stack/engine-conf"
  printf 'ARI_USERNAME=voipapp\nDATABASE_URL=postgres://atsapbx_app@postgres:5432/atsapbx?sslmode=disable\nATSAPBX_JWT_PREVIOUS_KEYS=\n' \
    | tee "$T/stack/.env" > "$T/stack/app.env"
  printf 'ARI_PASSWORD_FILE=/run/atsapbx/secrets/ari_password\nPOSTGRES_PASSWORD=\n' > "$T/ct.env"
}
orun() {
  PATH="$T/bin:$PATH" ATSAPBX_ETC_DIR="$T/etc" ATSAPBX_RUN_DIR="$T/run" ATSAPBX_AUDIT_ROOT_USER="$(cat "$T/me")" \
    bash "$AUDIT" --env staging --deploy-user "$(cat "$T/me")" >"$T/out" 2>&1
}
oexpect_fail() { # <substring in output>
  ! orun || fail "audit passed, expected failure"
  assert_contains "$T/out" "$1"
  assert_not_contains "$T/out" "$SECRET_VALUE"
}
t_openbao_clean() {
  osetup; orun || { cat "$T/out"; fail "clean OpenBao stack failed"; }
  assert_contains "$T/out" no_plain_secrets_on_disk; assert_contains "$T/out" "secrets: OpenBao"
}
# D-110: where the secrets live, without OpenBao (not migrated, or off).
t_secrets_mode_plain() {
  setup; run_audit || { cat "$T/out"; fail "clean host failed"; }
  assert_contains "$T/out" "secrets: plain (OpenBao not migrated yet)"
  echo OPENBAO=off >> "$T/etc/staging/host.env"
  run_audit || { cat "$T/out"; fail "OpenBao-off host failed"; }
  assert_contains "$T/out" "secrets: plain (OpenBao off, D-110)"
}
t_openbao_secrets_dir_left() { osetup; mkdir "$T/stack/secrets"; oexpect_fail "$T/stack/secrets still exists"; }
t_openbao_engine_conf_on_disk() { osetup; mkdir "$T/stack/engine-conf"; oexpect_fail "engine-conf still exists"; }
t_openbao_env_line() { osetup; echo "ATSAPBX_JWT_KEY=$SECRET_VALUE" >> "$T/stack/.env"; oexpect_fail "plain secret(s) in $T/stack/.env: ATSAPBX_JWT_KEY"; }
t_openbao_media_key_line() { osetup; echo "ATSAPBX_MEDIA_SIGNING_KEY=$SECRET_VALUE" >> "$T/stack/.env"; oexpect_fail "plain secret(s) in $T/stack/.env: ATSAPBX_MEDIA_SIGNING_KEY"; }
t_dev_media_key_literal() {
  setup
  echo "ATSAPBX_MEDIA_SIGNING_KEY=ccccccccccccccccccccccccccccccccdddddddddddddddddddddddddddddddd" >> "$T/stack/app.env"
  expect_fail "dev media signing key literal in $T/stack/app.env"
}
t_openbao_url_password() {
  osetup; echo "DATABASE_WORKER_URL=postgres://atsap_outbox_worker:$SECRET_VALUE@postgres/atsapbx" >> "$T/stack/app.env"
  oexpect_fail "a database URL with a password in $T/stack/app.env"
}
t_openbao_container_env() {
  osetup; echo "POSTGRES_PASSWORD=$SECRET_VALUE" >> "$T/ct.env"
  oexpect_fail "plain secret(s) in the environment of container atsapbx-app-1: POSTGRES_PASSWORD"
}
t_openbao_engine_conf_missing() { osetup; rm -r "$T/run/engine-conf"; oexpect_fail "missing: $T/run/engine-conf"; }

for t in t_clean t_container_env t_env_file t_engine_conf t_secret_mode t_secret_owner t_host_env_owner t_port_published t_port_loopback_ok \
  t_openbao_clean t_openbao_secrets_dir_left t_openbao_engine_conf_on_disk t_openbao_env_line t_openbao_media_key_line t_dev_media_key_literal t_openbao_url_password \
  t_openbao_container_env t_openbao_engine_conf_missing t_secrets_mode_plain; do
  run_test "$t"
done
finish
