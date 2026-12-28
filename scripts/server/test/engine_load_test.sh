#!/usr/bin/env bash
# K tier (prod-readiness task 1.2, design D3, D13): Asterisk loads the
# rendered engine configuration in a throwaway container, and AMI accepts
# a login from the stack's internal network only.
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

docker network create --subnet "$VOIP_NET" "$ID-voip" >/dev/null
docker network create --subnet "$OTHER_NET" "$ID-other" >/dev/null
mounts=()
for f in "$W"/out/*.conf; do mounts+=(-v "$f:/etc/asterisk/$(basename "$f"):ro"); done
# As in the server compose: files 0640, the container gets their group.
# No database here: "postgres" resolves to loopback so its drivers fail fast.
docker run -d --name "$ID-ast" --network "$ID-voip" --add-host postgres:127.0.0.1 --group-add "$(id -g)" "${mounts[@]}" "$IMAGE" >/dev/null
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

for t in engine_starts_on_rendered_set transports_bind_published_port rtp_logger_and_http_loaded \
  no_development_endpoint ami_login_from_internal_network_accepted ami_wrong_secret_refused \
  ami_login_from_second_network_refused; do
  run_test "$t"
done
finish
