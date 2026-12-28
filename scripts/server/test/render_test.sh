#!/usr/bin/env bash
# Templates and expected output hold literal ${...} on purpose.
# shellcheck disable=SC2016
# K tier (prod-readiness task 1.2, design D3): render-engine-conf.sh on
# fixtures. Hermetic: needs bash, awk, openssl and coreutils only.
#   scripts/server/test/render_test.sh
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
RENDER="$ROOT/scripts/server/render-engine-conf.sh"
TEMPLATES="$ROOT/core/conf.prod"
FIX="$HERE/fixtures"
# shellcheck source=scripts/server/test/lib.sh
. "$HERE/lib.sh"

SECRET_FILES=(ari_password ami_password engine_db_password postgres_password app_db_password worker_db_password)
RENDERED=(ari manager http pjsip rtp logger modules res_pgsql cdr_pgsql cel_pgsql)
BOOTSTRAP="$ROOT/scripts/server/bootstrap.sh"

# render: renders the real templates with the fixtures
# into $T/out, secrets in $T/secrets.
render() {
  bash "$RENDER" --templates "${TPL:-$TEMPLATES}" --secrets "$T/secrets" --out "$T/out" \
    --env-file "$FIX/app.env" --env-file "${HOSTENV:-$FIX/host.env}"
}

first_run_generates_secrets_0600() {
  render >/dev/null
  assert_eq "$(mode_of "$T/secrets")" 700 "secrets dir mode"
  local f values=()
  for f in "${SECRET_FILES[@]}"; do
    [ -s "$T/secrets/$f" ] || fail "missing secret $f"
    assert_eq "$(mode_of "$T/secrets/$f")" 600 "$f mode"
    local v; v="$(cat "$T/secrets/$f")"
    [ "${#v}" -ge 32 ] || fail "$f shorter than 32 characters"
    [[ "$v" =~ ^[A-Za-z0-9_-]+$ ]] || fail "$f is not URL-safe"
    values+=("$v")
  done
  assert_eq "$(printf '%s\n' "${values[@]}" | sort -u | wc -l)" "${#SECRET_FILES[@]}" "distinct secrets"
}

second_run_keeps_secrets() {
  render >/dev/null
  local before; before="$(cat "$T"/secrets/*)"
  render >/dev/null
  assert_eq "$(cat "$T"/secrets/*)" "$before" "secrets after a second run"
}

renders_real_templates() {
  render >/dev/null
  local n
  for n in "${RENDERED[@]}"; do
    [ -f "$T/out/$n.conf" ] || fail "missing $n.conf"
    assert_eq "$(mode_of "$T/out/$n.conf")" 640 "$n.conf mode"
    assert_not_contains "$T/out/$n.conf" 'devpassword'
    assert_not_contains "$T/out/$n.conf" '${'
  done
  assert_eq "$(mode_of "$T/out")" 750 "out dir mode"
  assert_contains "$T/out/ari.conf" "password = $(cat "$T/secrets/ari_password")"
  assert_contains "$T/out/manager.conf" "secret = $(cat "$T/secrets/ami_password")"
  assert_contains "$T/out/res_pgsql.conf" "dbpass = $(cat "$T/secrets/engine_db_password")"
  assert_contains "$T/out/cdr_pgsql.conf" "password = $(cat "$T/secrets/postgres_password")"
  assert_contains "$T/out/cel_pgsql.conf" "user = asterisk"
  # Task 1.7: without it Asterisk warns and assumes LATIN9.
  assert_contains "$T/out/cdr_pgsql.conf" "encoding = UTF8"
  assert_contains "$T/out/cel_pgsql.conf" "encoding = UTF8"
}

ami_permits_only_internal_network() {
  render >/dev/null
  assert_contains "$T/out/manager.conf" 'deny = 0.0.0.0/0.0.0.0'
  assert_eq "$(grep -c '^permit' "$T/out/manager.conf")" 1 "one permit line"
  assert_contains "$T/out/manager.conf" 'permit = 10.250.1.0/24'
}

no_version_in_headers() {
  render >/dev/null
  assert_contains "$T/out/pjsip.conf" 'user_agent = AtsaPBX'
  assert_contains "$T/out/http.conf" 'servername = AtsaPBX'
  ! grep -Eiq '(user_agent|servername) *=.*[0-9]' "$T/out/pjsip.conf" "$T/out/http.conf" \
    || fail "a version number in user_agent or servername"
}

ports_and_addresses_from_host_env() {
  render >/dev/null
  assert_eq "$(grep -c '^bind = 0.0.0.0:5160$' "$T/out/pjsip.conf")" 2 "udp and tcp bind on SIP_PORT"
  assert_contains "$T/out/pjsip.conf" 'external_signaling_address = 203.0.113.10'
  assert_contains "$T/out/rtp.conf" 'rtpstart = 20000'
  assert_contains "$T/out/rtp.conf" 'rtpend = 20199'
  assert_contains "$T/out/logger.conf" 'security => security'
}

# nat_and_rtp_per_env: task 1.4, each environment's host.env as the
# bootstrap writes it. Asterisk is on a Docker bridge network; the public
# IPv4 is on the host, so everything outside RFC 1918 gets that address.
nat_and_rtp_per_env() {
  local e sip start end tr
  for e in staging production; do
    bash "$BOOTSTRAP" --env "$e" --print-host-env > "$T/host-$e.env"
    rm -rf "$T/out"
    HOSTENV="$T/host-$e.env" render >/dev/null
    case "$e" in
      staging) sip=5160 start=20000 end=20199 ;;
      production) sip=5060 start=10000 end=10999 ;;
    esac
    for tr in transport-udp transport-tcp; do
      # The transport's section, up to the next one.
      awk -v s="[$tr]" '$0 == s { on = 1; next } /^\[/ { on = 0 } on' "$T/out/pjsip.conf" > "$T/$tr"
      assert_contains "$T/$tr" "bind = 0.0.0.0:${sip}"
      assert_contains "$T/$tr" 'external_signaling_address = 65.21.108.94'
      assert_contains "$T/$tr" 'external_media_address = 65.21.108.94'
      assert_eq "$(grep '^local_net = ' "$T/$tr" | sort | tr '\n' ' ')" \
        'local_net = 10.0.0.0/8 local_net = 172.16.0.0/12 local_net = 192.168.0.0/16 ' "$e $tr local_net"
    done
    # The stack's own network (pinned per stack) is inside 10.0.0.0/8.
    [[ "$(awk -F= '$1 == "VOIP_SUBNET" { print $2 }' "$T/host-$e.env")" == 10.* ]] \
      || fail "$e VOIP_SUBNET outside local_net"
    assert_eq "$(grep -cE '^(rtpstart = '"$start"'|rtpend = '"$end"'|strictrtp = yes|icesupport = yes)$' "$T/out/rtp.conf")" 4 "$e rtp.conf"
  done
}

security_log_required() {
  render >/dev/null
  assert_contains "$T/out/modules.conf" 'require = res_security_log.so'
  assert_contains "$T/out/modules.conf" 'autoload = yes'
  assert_contains "$T/out/logger.conf" 'security => security'
}

env_file_passwords_never_rendered() {
  # app.env carries POSTGRES_PASSWORD/ARI_PASSWORD=devpassword123; only
  # the secrets directory may supply secrets, so the render succeeds.
  render >/dev/null
  assert_not_contains "$T/out/cdr_pgsql.conf" 'devpassword'
  assert_not_contains "$T/out/ari.conf" 'devpassword'
}

only_named_variables_substituted() {
  mkdir -p "$T/tpl"
  printf '%s\n' 'exten => _X.,1,Set(A=$[1+1]) $HOME $EXTEN ${PUBLIC_IP}' > "$T/tpl/x.conf.tmpl"
  TPL="$T/tpl" render >/dev/null
  assert_eq "$(cat "$T/out/x.conf")" 'exten => _X.,1,Set(A=$[1+1]) $HOME $EXTEN 203.0.113.10'
}

refuses_unrendered_placeholder() {
  mkdir -p "$T/tpl"
  printf '%s\n' 'a = ${PUBLIC_IP}' > "$T/tpl/ok.conf.tmpl"
  printf '%s\n' 'x = ${NOT_A_NAMED_VAR}' > "$T/tpl/bad.conf.tmpl"
  mkdir -p "$T/out"; echo previous > "$T/out/ok.conf"
  if TPL="$T/tpl" render 2>"$T/err"; then fail "render succeeded"; fi
  assert_contains "$T/err" 'bad.conf'
  assert_contains "$T/err" 'unrendered'
  assert_eq "$(cat "$T/out/ok.conf")" previous "out dir untouched on refusal"
  [ ! -e "$T/out/bad.conf" ] || fail "refused file installed"
}

refuses_devpassword() {
  mkdir -p "$T/tpl"
  printf '%s\n' 'secret = devpassword123' > "$T/tpl/legacy.conf.tmpl"
  if TPL="$T/tpl" render 2>"$T/err"; then fail "render succeeded"; fi
  assert_contains "$T/err" 'legacy.conf'
  assert_contains "$T/err" 'devpassword'
  [ ! -e "$T/out/legacy.conf" ] || fail "refused file installed"
}

refuses_missing_variable() {
  grep -v '^PUBLIC_IP=' "$FIX/host.env" > "$T/host.env"
  if HOSTENV="$T/host.env" render 2>"$T/err"; then fail "render succeeded"; fi
  assert_contains "$T/err" 'PUBLIC_IP'
}

refuses_malformed_value() {
  sed 's/^SIP_PORT=.*/SIP_PORT=5160;x/' "$FIX/host.env" > "$T/host.env"
  if HOSTENV="$T/host.env" render 2>"$T/err"; then fail "render succeeded"; fi
  assert_contains "$T/err" 'SIP_PORT'
}

refuses_weak_secret() {
  install -d -m 0700 "$T/secrets"
  (umask 077; echo short > "$T/secrets/ami_password")
  if render 2>"$T/err"; then fail "render succeeded"; fi
  assert_contains "$T/err" 'ami_password'
}

rerender_keeps_inode() {
  # The compose file bind-mounts single files; a re-render (rotation)
  # must write in place or the container keeps the old inode.
  render >/dev/null
  local before; before="$(stat -c %i "$T/out/ari.conf")"
  rm "$T/secrets/ari_password"
  render >/dev/null
  assert_eq "$(stat -c %i "$T/out/ari.conf")" "$before" "inode after re-render"
  assert_contains "$T/out/ari.conf" "password = $(cat "$T/secrets/ari_password")"
}

# Task 2.5: on a stack running from OpenBao the secrets directory is the
# deploy's Agent output; a missing value is refused, never generated, and
# nothing is installed.
no_generate_refuses_missing_and_installs_nothing() {
  render >/dev/null
  cp -R "$T/out" "$T/out.before"
  rm "$T/secrets/ami_password"
  if bash "$RENDER" --templates "$TEMPLATES" --secrets "$T/secrets" --out "$T/out" --no-generate \
    --env-file "$FIX/app.env" --env-file "$FIX/host.env" 2>"$T/err"; then fail "rendered with a missing secret"; fi
  assert_contains "$T/err" "ami_password missing"
  [ ! -e "$T/secrets/ami_password" ] || fail "a secret was generated under --no-generate"
  diff -r "$T/out.before" "$T/out" >/dev/null || fail "--out changed on refusal"
}

no_generate_renders_existing() {
  render >/dev/null
  bash "$RENDER" --templates "$TEMPLATES" --secrets "$T/secrets" --out "$T/out2" --no-generate \
    --env-file "$FIX/app.env" --env-file "$FIX/host.env" > "$T/log"
  assert_not_contains "$T/log" "generated secret"
  diff -r "$T/out" "$T/out2" >/dev/null || fail "--no-generate rendered something else"
}

for t in first_run_generates_secrets_0600 second_run_keeps_secrets renders_real_templates \
  ami_permits_only_internal_network no_version_in_headers ports_and_addresses_from_host_env \
  nat_and_rtp_per_env security_log_required \
  env_file_passwords_never_rendered only_named_variables_substituted \
  refuses_unrendered_placeholder refuses_devpassword refuses_missing_variable \
  refuses_malformed_value refuses_weak_secret rerender_keeps_inode \
  no_generate_refuses_missing_and_installs_nothing no_generate_renders_existing; do
  run_test "$t"
done
finish
