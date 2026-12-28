#!/usr/bin/env bash
# K tier (prod-readiness tasks 1.2, 1.4, 1.5; design D3, D13): Asterisk
# loads the rendered engine configuration in a throwaway container, AMI
# accepts a login from the stack's internal network only, and a failed
# REGISTER lands in the security log on a host directory laid out as the
# bootstrap lays out ASTERISK_LOG_DIR (2770, the container writing through
# its supplementary group).
#
#   CORE_IMAGE=atsap-core:dev scripts/server/test/engine_load_test.sh
#
# Needs Docker and an atsap-core image (CORE_IMAGE, default atsap-core:dev;
# `make docker-build` gives atsap-core:local). Creates and removes its own
# container and two networks; touches nothing else (no database: the
# realtime and CDR drivers log connection errors, which is expected here).
set -euo pipefail
export LC_ALL=C
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
IMAGE="${CORE_IMAGE:-atsap-core:dev}"
# shellcheck source=scripts/server/test/lib.sh
. "$HERE/lib.sh"

docker image inspect "$IMAGE" >/dev/null 2>&1 || { echo "image $IMAGE not found (set CORE_IMAGE)" >&2; exit 2; }

ID="atsapbx-k-$$"
VOIP_NET="10.254.101.0/24"
OTHER_NET="10.254.102.0/24"
W="$(mktemp -d)"
cleanup() {
  docker rm -f "$ID-ast" >/dev/null 2>&1 || true
  docker network rm "$ID-voip" "$ID-other" >/dev/null 2>&1 || true
  rm -rf "$W"
}
trap cleanup EXIT

sed "s|^VOIP_SUBNET=.*|VOIP_SUBNET=${VOIP_NET}|" "$HERE/fixtures/host.env" > "$W/host.env"
bash "$ROOT/scripts/server/render-engine-conf.sh" --templates "$ROOT/core/conf.prod" \
  --secrets "$W/secrets" --out "$W/out" --env-file "$HERE/fixtures/app.env" --env-file "$W/host.env" >/dev/null
AMI_SECRET="$(cat "$W/secrets/ami_password")"
mkdir -m 2770 "$W/logs"

docker network create --subnet "$VOIP_NET" "$ID-voip" >/dev/null
docker network create --subnet "$OTHER_NET" "$ID-other" >/dev/null
mounts=()
for f in "$W"/out/*.conf; do mounts+=(-v "$f:/etc/asterisk/$(basename "$f"):ro"); done
# As in the server compose: files 0640, the container gets their group.
# No database here: "postgres" resolves to loopback so its drivers fail fast.
docker run -d --name "$ID-ast" --network "$ID-voip" --add-host postgres:127.0.0.1 --group-add "$(id -g)" \
  -v "$W/logs:/var/log/asterisk" "${mounts[@]}" "$IMAGE" >/dev/null
docker network connect "$ID-other" "$ID-ast"

cli() { docker exec "$ID-ast" asterisk -rx "$1"; }
ready=0
for _ in $(seq 1 120); do
  if cli 'core waitfullybooted' >/dev/null 2>&1 && grep -q Version <<<"$(cli 'core show settings' 2>/dev/null)"; then ready=1; break; fi
  sleep 1
done
[ "$ready" -eq 1 ] || { docker logs --tail 50 "$ID-ast" >&2; echo "Asterisk did not boot" >&2; exit 1; }

engine_starts_on_rendered_set() {
  cli 'core show settings' > "$T/settings"
  assert_contains "$T/settings" 'Version'
  cli 'module show like res_pjsip.so' > "$T/mod"
  assert_contains "$T/mod" 'Running'
}

transports_bind_published_port() {
  cli 'pjsip show transports' > "$T/tr"
  assert_contains "$T/tr" 'transport-udp'
  assert_contains "$T/tr" 'transport-tcp'
  assert_contains "$T/tr" '0.0.0.0:5160'
}

rtp_logger_and_http_loaded() {
  cli 'rtp show settings' > "$T/rtp"
  assert_contains "$T/rtp" '20000'
  assert_contains "$T/rtp" '20199'
  cli 'logger show channels' > "$T/log"
  assert_contains "$T/log" 'security'
  cli 'http show status' > "$T/http"
  assert_contains "$T/http" 'AtsaPBX'
}

nat_and_ice_settings_loaded() {
  cli 'pjsip show transport transport-udp' > "$T/tr"
  grep -Eq '^ *external_signaling_address +: 203\.0\.113\.10$' "$T/tr" || fail "external_signaling_address not applied"
  grep -Eq '^ *external_media_address +: 203\.0\.113\.10$' "$T/tr" || fail "external_media_address not applied"
  assert_eq "$(grep -cE '^ *local_net +: (172\.16\.0\.0/255\.240\.0\.0|10\.0\.0\.0/255\.0\.0\.0|192\.168\.0\.0/255\.255\.0\.0)$' "$T/tr")" 3 "local_net entries"
  cli 'rtp show settings' > "$T/rtp"
  grep -Eiq 'Strict RTP: +(Yes|Seqno)' "$T/rtp" || fail "strictrtp not on: $(grep -i strict "$T/rtp")"
  grep -Eiq 'ICE support: +Yes' "$T/rtp" || fail "icesupport not on: $(grep -i ice "$T/rtp")"
}

security_log_module_required_and_running() {
  cli 'module show like res_security_log.so' > "$T/mod"
  assert_contains "$T/mod" 'Running'
}

# Task 1.7: CDR and CEL name their client encoding (Asterisk otherwise
# warns at load and assumes LATIN9).
pgsql_encoding_specified() {
  { docker logs "$ID-ast" 2>&1; cat "$W"/logs/messages* 2>/dev/null || true; } > "$T/boot"
  [ -s "$T/boot" ] || fail "no boot log to inspect"
  assert_not_contains "$T/boot" 'Encoding not specified'
}

# sip_request <network> <method> <user>: one UDP SIP request to the engine
# from a throwaway container on <network>; prints the reply.
sip_request() {
  docker run --rm --network "$1" -e HOST="$ID-ast" -e METHOD="$2" -e SIPUSER="$3" --entrypoint bash "$IMAGE" -c '
    exec 3<>"/dev/udp/$HOST/5160"
    printf -v msg "%s sip:%s:5160 SIP/2.0\r\nVia: SIP/2.0/UDP 192.0.2.1:5060;branch=z9hG4bKk%s;rport\r\nMax-Forwards: 70\r\nFrom: <sip:%s@%s>;tag=k%s\r\nTo: <sip:%s@%s>\r\nCall-ID: k-tier-%s\r\nCSeq: 1 %s\r\nContact: <sip:%s@192.0.2.1:5060>\r\nExpires: 60\r\nContent-Length: 0\r\n\r\n" \
      "$METHOD" "$HOST" "$RANDOM" "$SIPUSER" "$HOST" "$RANDOM" "$SIPUSER" "$HOST" "$RANDOM" "$METHOD" "$SIPUSER"
    printf "%s" "$msg" | cat >&3   # one write, one datagram
    timeout 3 dd bs=4000 count=1 <&3 2>/dev/null' 2>&1
}

# register_unknown_user: an unauthenticated REGISTER for a user no
# endpoint has, from a second container on the stack network.
register_unknown_user() { sip_request "$ID-voip" REGISTER 9999 | head -1; }

failed_register_written_to_host_security_log() {
  local reply=""
  for _ in 1 2 3; do
    reply="$(register_unknown_user)"
    grep -q '^SIP/2.0 401' <<<"$reply" && break
    sleep 1
  done
  grep -q '^SIP/2.0 401' <<<"$reply" || fail "no 401 for the REGISTER: ${reply}"
  for _ in $(seq 1 10); do
    grep -q 'SecurityEvent="InvalidAccountID"' "$W/logs/security" 2>/dev/null && break
    sleep 1
  done
  [ -f "$W/logs/security" ] || fail "no security log on the host directory"
  grep 'SecurityEvent="InvalidAccountID"' "$W/logs/security" | tail -1 > "$T/line"
  # The prefix and fields the crowdsecurity/asterisk parser reads.
  grep -Eq '^\[[0-9]{4}-[0-9]{2}-[0-9]{2} [0-9:]{8}\] SECURITY\[[0-9]+\] res_security_log\.c: SecurityEvent="InvalidAccountID",EventTV="[^"]+",Severity="Error",Service="PJSIP",EventVersion="1",AccountID="9999",SessionID="[^"]+",LocalAddress="IPV4/UDP/[0-9.]+/5160",RemoteAddress="IPV4/UDP/[0-9.]+/[0-9]+"' "$T/line" \
    || fail "unexpected security line: $(cat "$T/line")"
  # Readable on the host (CrowdSec, logrotate), and in the directory's group.
  assert_eq "$(stat -c '%a %g' "$W/logs/security")" "644 $(id -g)" "security log mode and group"
}

no_development_endpoint() {
  cli 'pjsip show endpoints' > "$T/ep"
  ! grep -Eq '^ *Endpoint: *100[01]\b' "$T/ep" || fail "a static development endpoint is loaded"
}

# ami_login <network> <secret>: the AMI greeting and login response.
ami_login() {
  docker run --rm --network "$1" -e SECRET="$2" -e HOST="$ID-ast" --entrypoint bash "$IMAGE" -c '
    exec 3<>"/dev/tcp/$HOST/5038" || exit 0
    printf "Action: Login\r\nUsername: voipapp\r\nSecret: %s\r\n\r\n" "$SECRET" >&3
    timeout 5 cat <&3 || true' 2>&1
}

ami_login_from_internal_network_accepted() {
  ami_login "$ID-voip" "$AMI_SECRET" > "$T/ami"
  assert_contains "$T/ami" 'Authentication accepted'
}

ami_wrong_secret_refused() {
  ami_login "$ID-voip" wrong-secret-0000000000000000000000 > "$T/ami"
  assert_not_contains "$T/ami" 'Authentication accepted'
}

ami_login_from_second_network_refused() {
  ami_login "$ID-other" "$AMI_SECRET" > "$T/ami"
  assert_contains "$T/ami" 'Asterisk Call Manager'
  assert_not_contains "$T/ami" 'Authentication accepted'
}

# nc_probe ari|ami <value>: the login rotate-engine-secrets.sh makes, the
# same way (busybox nc from a postgres:16-alpine container on the stack
# network, the credential on stdin); prints the engine's reply.
nc_probe() {
  local input
  if [ "$1" = ari ]; then input="$(printf 'voipapp:%s' "$2" | base64 | tr -d '\n')"; else input="$2"; fi
  printf '%s\n' "$input" | docker run --rm -i --network "$ID-voip" -e HOST="$ID-ast" -e KIND="$1" \
    --entrypoint sh "${POSTGRES_IMAGE:-postgres:16-alpine}" -c '
    IFS= read -r cred
    if [ "$KIND" = ari ]; then
      printf "GET /ari/asterisk/info HTTP/1.0\r\nHost: asterisk\r\nAuthorization: Basic %s\r\n\r\n" "$cred" \
        | nc -w 5 "$HOST" 8088 | head -n 1
    else
      printf "Action: Login\r\nUsername: voipapp\r\nSecret: %s\r\nEvents: off\r\n\r\nAction: Logoff\r\n\r\n" "$cred" \
        | nc -w 5 "$HOST" 5038
    fi' 2>&1
}

# Task 1.6: a re-render in place (the single-file bind mounts) followed by
# `manager reload` and `module reload res_ari.so` makes the engine take new
# ARI and AMI values and refuse the old ones, without a restart. Runs last:
# it rotates the two secrets.
reload_takes_rotated_ari_ami() {
  local old_ari old_ami new_ari new_ami
  old_ari="$(cat "$W/secrets/ari_password")" old_ami="$(cat "$W/secrets/ami_password")"
  nc_probe ari "$old_ari" > "$T/r"; grep -q '^HTTP/1.1 200' "$T/r" || fail "ARI refuses its value before: $(cat "$T/r")"
  rm "$W/secrets/ari_password" "$W/secrets/ami_password"
  bash "$ROOT/scripts/server/render-engine-conf.sh" --templates "$ROOT/core/conf.prod" \
    --secrets "$W/secrets" --out "$W/out" --env-file "$HERE/fixtures/app.env" --env-file "$W/host.env" >/dev/null
  new_ari="$(cat "$W/secrets/ari_password")" new_ami="$(cat "$W/secrets/ami_password")"
  cli 'manager reload' >/dev/null
  cli 'module reload res_ari.so' >/dev/null
  nc_probe ari "$new_ari" > "$T/r"; grep -q '^HTTP/1.1 200' "$T/r" || fail "ARI refuses the new value: $(cat "$T/r")"
  nc_probe ari "$old_ari" > "$T/r"; grep -q '^HTTP/1.1 401' "$T/r" || fail "ARI still accepts the old value: $(cat "$T/r")"
  nc_probe ami "$new_ami" > "$T/r"; assert_contains "$T/r" 'Authentication accepted'
  nc_probe ami "$old_ami" > "$T/r"; assert_not_contains "$T/r" 'Authentication accepted'
  assert_contains "$T/r" 'Asterisk Call Manager'
}

for t in engine_starts_on_rendered_set transports_bind_published_port rtp_logger_and_http_loaded \
  nat_and_ice_settings_loaded security_log_module_required_and_running pgsql_encoding_specified \
  failed_register_written_to_host_security_log no_development_endpoint ami_login_from_internal_network_accepted ami_wrong_secret_refused \
  ami_login_from_second_network_refused reload_takes_rotated_ari_ami; do
  run_test "$t"
done
finish
