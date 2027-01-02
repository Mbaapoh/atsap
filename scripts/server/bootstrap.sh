#!/usr/bin/env bash
# Sets up one AtsaPBX stack on the SHARED host 65.21.108.94 (D-108, D-109;
# prod-readiness design D1, D2, D7). The host already runs Docker, ufw,
# Traefik (network traefik_public, resolver `le`) and other services, so
# this script adds only what AtsaPBX needs and never resets the firewall,
# restarts Docker, or changes SSH. Idempotent. Run as root, once per
# environment:
#
#   ssh -i ~/.ssh/mbaapoh-hetzner-labs root@65.21.108.94 \
#     'SIP_ALLOW="154.126.166.7" bash -s -- --env staging' < scripts/server/bootstrap.sh
#
#   (production also needs DEPLOY_PUBKEY="ssh-ed25519 ... deploy-prod")
#
#   A self-hosted install may run without OpenBao (D-110, task 2.10): pass
#   OPENBAO=off once; it is kept in host.env for later runs (OPENBAO=on
#   turns it back on). Refused on a stack already running from OpenBao.
#
# Print what an environment gets, without root and without touching
# anything (the K-tier tests use these): its host.env, its DOCKER-USER
# rules, its logrotate snippet, its CrowdSec acquisition file:
#
#   bash scripts/server/bootstrap.sh --env staging --print-host-env
#   bash scripts/server/bootstrap.sh --env staging --print-host-env-path
#   bash scripts/server/bootstrap.sh --env staging --print-firewall
#   bash scripts/server/bootstrap.sh --env staging --print-logrotate
#   bash scripts/server/bootstrap.sh --env staging --print-acquis
#   bash scripts/server/bootstrap.sh --env staging --print-openbao-logrotate
#
# And, for the K tests, issue the stack's OpenBao internal CA and server
# certificate into two directories (no root, no chown, nothing else):
#
#   bash scripts/server/bootstrap.sh --env staging --openbao-tls <ca dir> <tls dir>
#
# Per environment:
#   staging    /opt/atsapbx       user deploy       compose project atsapbx
#   production /opt/atsapbx-prod  user deploy-prod  compose project atsapbx-prod
#
# Adds:
#   - /etc/atsapbx/<env>/host.env (root:root 0644, in a root-owned 0755
#     directory, task 1.7): the stack's non-secret settings (design D1),
#     including its published ports (design D2 port plan: production on
#     the standard ports, staging on an offset set). Outside the
#     deploy-owned stack directory, so the deploy user cannot replace it;
#     deploy.sh and rotate-engine-secrets.sh read it there. A host.env left
#     in the stack directory by an earlier bootstrap is removed;
#   - the deploy user (docker group) for GitHub Actions, whose key is locked
#     to a forced command (the stack's deploy gate): unpack the stack in its
#     directory (never host.env, secrets/ or engine-conf/), log in to GHCR,
#     run deploy.sh <sha> for that environment. Nothing else;
#   - firewall rules for the stack's own ports only: SIP (udp/tcp) and the
#     RTP range accepted from SIP_ALLOW and dropped from anyone else, in ufw
#     and in a per-stack chain jumped to from DOCKER-USER (Docker-published
#     ports bypass ufw); a re-run removes the stack's previous port rules;
#   - the stack's Asterisk log directory on the host (ASTERISK_LOG_DIR,
#     /var/log/atsapbx/<env>/asterisk, 2770 root:<deploy group>), bound
#     over /var/log/asterisk by the compose file, and a logrotate snippet
#     keeping 14 days of it (task 1.5);
#   - CrowdSec (security engine + iptables firewall bouncer on INPUT and
#     DOCKER-USER) reading sshd, Traefik's access log and each stack's
#     Asterisk security log (crowdsecurity/asterisk: failed SIP
#     authentication and user enumeration), so every site
#     behind Traefik is covered; attacking IPs are shared with, and the
#     community blocklist received from, CrowdSec's central API; no
#     console enrolment (host-wide, shared by both stacks);
#   - unattended security upgrades (host-wide);
#   - OpenBao's host side (task 2.2, design D14.1): warns when
#     swap is on (OpenBao does not lock its memory; accepted risk, D-109); the stack's internal
#     CA (/etc/atsapbx/<env>/openbao/ca, root 0700, key 0600) and the
#     server certificate for openbao.internal (1 year, reissued within 30
#     days of expiry; tls/ is 0750 root:65532 and the key 0440, so only
#     root and the server's uid read it); the audit directory
#     /var/lib/atsapbx/<env>/openbao-audit (65532, 0700) with 90 days of
#     logrotate and SIGHUP; staging's unseal key directory (root 0700,
#     OQ-12b; bao-init.sh writes the key); a timer renewing the issuer
#     token (bao-configure.sh writes it) every 12 hours.
set -euo pipefail

USAGE="usage: bootstrap.sh --env staging|production [--print-host-env|--print-host-env-path|--print-firewall|--print-logrotate|--print-acquis|--print-openbao-logrotate|--openbao-tls <ca dir> <tls dir>]"
ENV_NAME="" PRINT="" TLS_ONLY="" TEST_CA_DIR="" TEST_TLS_DIR=""
while [ $# -gt 0 ]; do
  case "$1" in
    --env) ENV_NAME="${2:-}"; shift 2 ;;
    --print-host-env | --print-host-env-path | --print-firewall | --print-logrotate | --print-acquis \
      | --print-openbao-logrotate) PRINT="${1#--print-}"; shift ;;
    --openbao-tls)
      [ $# -ge 3 ] || { echo "$USAGE" >&2; exit 2; }
      TLS_ONLY=1 TEST_CA_DIR="$2" TEST_TLS_DIR="$3"; shift 3 ;;
    *) echo "$USAGE" >&2; exit 2 ;;
  esac
done

PUBLIC_IP="${PUBLIC_IP:-65.21.108.94}"
case "$ENV_NAME" in
  staging)
    APP_DIR=/opt/atsapbx
    PROJECT=atsapbx
    DEPLOY_USER=deploy
    GATE=/usr/local/bin/atsapbx-deploy-gate
    CHAIN=ATSAPBX-SIP
    SITE_ADDRESS=atsap.uat.mbaapoh.com
    TRAEFIK_ROUTER=atsapbx-uat
    VOIP_SUBNET="${VOIP_SUBNET:-10.201.1.0/24}"
    SECRETS_SUBNET="${SECRETS_SUBNET:-10.201.3.0/24}"
    SIP_PORT=5160 SIP_TLS_PORT=5161 RTP_START=20000 RTP_END=20199
    TURN_PORT=3479 TURN_TLS_PORT=5350 TURN_RELAY_START=49408 TURN_RELAY_END=49535
    PROFILES=staging SMTP_ADDR=mailpit:1025 SMTP_INSECURE=true
    DEFAULT_PUBKEY='ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAILZg/ce8pn8fYYRi9QDXMpvGrCob0AEfwpZtSH4B19TQ atsapbx-staging-deploy@github-actions'
    # The ports D-108's first bootstrap opened, removed on the first re-run.
    LEGACY_SIP_PORT=5060 LEGACY_RTP=10000:10200
    ;;
  production)
    APP_DIR=/opt/atsapbx-prod
    PROJECT=atsapbx-prod
    DEPLOY_USER=deploy-prod
    GATE=/usr/local/bin/atsapbx-prod-deploy-gate
    CHAIN=ATSAPBX-PROD-SIP
    SITE_ADDRESS=atsap.mbaapoh.com
    TRAEFIK_ROUTER=atsapbx-prod
    VOIP_SUBNET="${VOIP_SUBNET:-10.201.2.0/24}"
    SECRETS_SUBNET="${SECRETS_SUBNET:-10.201.4.0/24}"
    SIP_PORT=5060 SIP_TLS_PORT=5061 RTP_START=10000 RTP_END=10999
    TURN_PORT=3478 TURN_TLS_PORT=5349 TURN_RELAY_START=49152 TURN_RELAY_END=49407
    PROFILES="" SMTP_ADDR="" SMTP_INSECURE=false
    DEFAULT_PUBKEY=""
    LEGACY_SIP_PORT="" LEGACY_RTP=""
    ;;
  *)
    echo "$USAGE" >&2; exit 2 ;;
esac
# The stack's host.env, root's, outside its stack directory (task 1.7).
HOST_ENV_DIR="/etc/atsapbx/${ENV_NAME}"
HOST_ENV_FILE="${HOST_ENV_DIR}/host.env"
# Where an earlier bootstrap wrote it (read once more, then removed).
LEGACY_HOST_ENV="${APP_DIR}/host.env"
PREV_HOST_ENV="$HOST_ENV_FILE"
[ -f "$PREV_HOST_ENV" ] || PREV_HOST_ENV="$LEGACY_HOST_ENV"
# Asterisk's logs, on the host (design D3 "Security log", task 1.5).
ASTERISK_LOG_DIR="/var/log/atsapbx/${ENV_NAME}/asterisk"
LOGROTATE_FILE="/etc/logrotate.d/atsapbx-${ENV_NAME}-asterisk"
ACQUIS_FILE="/etc/crowdsec/acquis.d/atsapbx-${ENV_NAME}-asterisk.yaml"
# OpenBao's host side (task 2.2). The server runs as distroless's nonroot
# uid in its image (deploy/openbao/Dockerfile).
OPENBAO_UID=65532
OPENBAO_DIR="${HOST_ENV_DIR}/openbao"
OPENBAO_CA_DIR="${OPENBAO_DIR}/ca"
OPENBAO_TLS_DIR="${OPENBAO_DIR}/tls"
OPENBAO_AUDIT_DIR="/var/lib/atsapbx/${ENV_NAME}/openbao-audit"
OPENBAO_LOGROTATE_FILE="/etc/logrotate.d/atsapbx-${ENV_NAME}-openbao-audit"
# Staging only (OQ-12b): where bao-init.sh writes the one unseal key.
OPENBAO_UNSEAL_DIR=""
[ "$ENV_NAME" != staging ] || OPENBAO_UNSEAL_DIR="${OPENBAO_DIR}/unseal"
# OpenBao on or off (D-110, task 2.10): OPENBAO from the caller, else the
# value already recorded, else on. Off: no OpenBao host side, no timers,
# and host.env names no OpenBao directory (deploy.sh then leaves out
# docker-compose.openbao.yml).
if [ -z "${OPENBAO:-}" ] && [ -f "$PREV_HOST_ENV" ]; then
  OPENBAO="$(sed -n 's/^OPENBAO=//p' "$PREV_HOST_ENV")"
fi
OPENBAO="${OPENBAO:-on}"
case "$OPENBAO" in on | off) ;; *) echo "OPENBAO must be on or off" >&2; exit 2 ;; esac
if [ "$OPENBAO" = off ] && [ -f "${HOST_ENV_DIR}/openbao-migrated" ]; then
  echo "refused: OPENBAO=off but ${ENV_NAME} runs from OpenBao (${HOST_ENV_DIR}/openbao-migrated)" >&2
  exit 1
fi
if [ "$OPENBAO" = off ]; then
  OPENBAO_TLS_DIR="" OPENBAO_AUDIT_DIR="" OPENBAO_UNSEAL_DIR=""
fi

# The allow-list: SIP_ALLOW from the caller, else the one already recorded.
if [ -z "${SIP_ALLOW:-}" ] && [ -f "$PREV_HOST_ENV" ]; then
  SIP_ALLOW="$(sed -n 's/^SIP_ALLOW=//p' "$PREV_HOST_ENV")"
fi
SIP_ALLOW="${SIP_ALLOW:-}"

host_env() {
  cat <<EOF
# Written by scripts/server/bootstrap.sh --env ${ENV_NAME}. Not secret.
# Re-run the bootstrap to change it; deploy.sh reads it on every deploy.
ATSAPBX_ENV=${ENV_NAME}
COMPOSE_PROJECT_NAME=${PROJECT}
COMPOSE_PROFILES=${PROFILES}
STACK_DIR=${APP_DIR}
SITE_ADDRESS=${SITE_ADDRESS}
TRAEFIK_ROUTER=${TRAEFIK_ROUTER}
PUBLIC_IP=${PUBLIC_IP}
VOIP_SUBNET=${VOIP_SUBNET}
SECRETS_SUBNET=${SECRETS_SUBNET}
ENGINE_CONF_GID=${ENGINE_CONF_GID}
SIP_PORT=${SIP_PORT}
SIP_TLS_PORT=${SIP_TLS_PORT}
RTP_START=${RTP_START}
RTP_END=${RTP_END}
TURN_PORT=${TURN_PORT}
TURN_TLS_PORT=${TURN_TLS_PORT}
TURN_RELAY_START=${TURN_RELAY_START}
TURN_RELAY_END=${TURN_RELAY_END}
SIP_ALLOW=${SIP_ALLOW}
SMTP_ADDR=${SMTP_ADDR}
SMTP_INSECURE=${SMTP_INSECURE}
ASTERISK_LOG_DIR=${ASTERISK_LOG_DIR}
OPENBAO=${OPENBAO}
OPENBAO_TLS_DIR=${OPENBAO_TLS_DIR}
OPENBAO_AUDIT_DIR=${OPENBAO_AUDIT_DIR}
OPENBAO_UNSEAL_DIR=${OPENBAO_UNSEAL_DIR}
EOF
}

# The firewall rules for this stack's ports (SIP udp/tcp and the RTP range:
# the host.env values the compose file publishes and rtp.conf uses), as
# iptables-restore input. Reads IFACE and KEEP_OLD (set below).
jumps() {
  echo "-I DOCKER-USER -i ${IFACE} -p udp --dport $1 -m conntrack --ctstate NEW -j ${CHAIN}"
  echo "-I DOCKER-USER -i ${IFACE} -p tcp --dport $1 -m conntrack --ctstate NEW -j ${CHAIN}"
  echo "-I DOCKER-USER -i ${IFACE} -p udp --dport $2 -m conntrack --ctstate NEW -j ${CHAIN}"
}
fw_rules() {
  echo "*filter"
  echo ":${CHAIN} - [0:0]"
  for ip in ${SIP_ALLOW//,/ }; do echo "-A ${CHAIN} -s ${ip} -j RETURN"; done
  echo "-A ${CHAIN} -j DROP"
  jumps "$SIP_PORT" "${RTP_START}:${RTP_END}"
  [ "$KEEP_OLD" -eq 0 ] || jumps "$OLD_SIP_PORT" "$OLD_RTP"
  echo "COMMIT"
}

# 14 days of the stack's Asterisk logs. copytruncate: Asterisk keeps its
# files open in append mode, and CrowdSec follows a truncated file. The
# directory is group-writable (the container writes through the deploy
# user's group), so logrotate needs `su`; it still runs as root.
logrotate_conf() {
  cat <<EOF
# Written by scripts/server/bootstrap.sh --env ${ENV_NAME} (prod-readiness 1.5).
${ASTERISK_LOG_DIR}/messages ${ASTERISK_LOG_DIR}/security {
    su root ${DEPLOY_USER}
    daily
    rotate 14
    maxage 14
    missingok
    notifempty
    compress
    delaycompress
    copytruncate
}
EOF
}

# CrowdSec reads the stack's security log as type asterisk (the
# crowdsecurity/asterisk collection's parser and scenarios).
acquis_conf() {
  cat <<EOF
# Written by scripts/server/bootstrap.sh --env ${ENV_NAME} (prod-readiness 1.5).
filenames:
  - ${ASTERISK_LOG_DIR}/security
labels:
  type: asterisk
EOF
}

# 90 days of OpenBao's file audit log (design D14.1). The server keeps the
# file open, so after the move SIGHUP makes it reopen a new one.
openbao_logrotate_conf() {
  cat <<EOF
# Written by scripts/server/bootstrap.sh --env ${ENV_NAME} (prod-readiness 2.2).
${OPENBAO_AUDIT_DIR}/audit.log {
    daily
    rotate 90
    maxage 90
    missingok
    notifempty
    compress
    delaycompress
    dateext
    # logrotate needs a user NAME for create; OpenBao runs as the numeric
    # distroless user 65532, which has none on the host. nocreate: the HUP
    # below makes OpenBao reopen its audit file, creating it as itself.
    nocreate
    sharedscripts
    postrotate
        docker ps -q --filter label=com.docker.compose.project=${PROJECT} --filter label=com.docker.compose.service=openbao | xargs -r docker kill --signal=HUP >/dev/null 2>&1 || true
    endscript
}
EOF
}

# openbao_tls <ca dir> <tls dir>: the stack's internal CA (10 years,
# created once) and the server certificate for openbao.internal (1 year,
# reissued within 30 days of expiry or when the CA changed). Prints
# "renewed" when it wrote a new server certificate. Keys are EC P-256 and
# never printed. As root it also sets the owners: the CA is root's alone;
# the server key is readable by root and the OpenBao uid only.
openbao_tls() (
  # A subshell: the umask stays here.
  ca="$1" tls="$2"
  umask 077
  mkdir -p "$ca" "$tls"
  chmod 0700 "$ca"
  if [ ! -s "$ca/ca.key" ] || [ ! -s "$ca/ca.crt" ]; then
    openssl req -x509 -new -nodes -newkey ec -pkeyopt ec_paramgen_curve:P-256 -sha256 -days 3650 \
      -subj "/CN=AtsaPBX ${ENV_NAME} OpenBao internal CA" \
      -addext basicConstraints=critical,CA:TRUE,pathlen:0 -addext keyUsage=critical,keyCertSign,cRLSign \
      -keyout "$ca/ca.key.new" -out "$ca/ca.crt.new" 2>/dev/null
    mv "$ca/ca.key.new" "$ca/ca.key"; mv "$ca/ca.crt.new" "$ca/ca.crt"
  fi
  chmod 0600 "$ca/ca.key"
  chmod 0644 "$ca/ca.crt"
  if [ -s "$tls/server.crt" ] && [ -s "$tls/server.key" ] \
    && openssl x509 -checkend $((30 * 86400)) -noout -in "$tls/server.crt" >/dev/null \
    && openssl verify -CAfile "$ca/ca.crt" "$tls/server.crt" >/dev/null 2>&1 \
    && cmp -s "$ca/ca.crt" "$tls/ca.crt"; then
    return 0
  fi
  tmp="$(mktemp -d)"
  openssl req -new -nodes -newkey ec -pkeyopt ec_paramgen_curve:P-256 -sha256 \
    -subj "/CN=openbao.internal" -keyout "$tmp/server.key" -out "$tmp/server.csr" 2>/dev/null
  printf '%s\n' "basicConstraints=critical,CA:FALSE" "keyUsage=critical,digitalSignature" \
    "extendedKeyUsage=serverAuth" "subjectAltName=DNS:openbao.internal" > "$tmp/ext"
  openssl x509 -req -sha256 -days 365 -in "$tmp/server.csr" -CA "$ca/ca.crt" -CAkey "$ca/ca.key" \
    -set_serial "0x$(openssl rand -hex 16)" -extfile "$tmp/ext" -out "$tmp/server.crt" 2>/dev/null
  cp "$ca/ca.crt" "$tmp/ca.crt"
  chmod 0644 "$tmp/server.crt" "$tmp/ca.crt"
  chmod 0440 "$tmp/server.key"
  chmod 0755 "$tls"
  if [ "$(id -u)" -eq 0 ]; then
    chown root:"$OPENBAO_UID" "$tmp/server.key" "$tls"
    chmod 0750 "$tls"
  fi
  mv -f "$tmp/ca.crt" "$tls/ca.crt"; mv -f "$tmp/server.key" "$tls/server.key"; mv -f "$tmp/server.crt" "$tls/server.crt"
  rm -rf "$tmp"
  echo renewed
)

if [ -n "$TLS_ONLY" ]; then
  case "$ENV_NAME" in staging | production) ;; *) echo "$USAGE" >&2; exit 2 ;; esac
  openbao_tls "$TEST_CA_DIR" "$TEST_TLS_DIR" >/dev/null
  exit 0
fi

case "$PRINT" in
  openbao-logrotate)
    [ "$OPENBAO" = on ] || { echo "OpenBao is off for ${ENV_NAME}: no audit log to rotate" >&2; exit 1; }
    openbao_logrotate_conf; exit 0 ;;
  host-env) ENGINE_CONF_GID="${ENGINE_CONF_GID:-1000}"; host_env; exit 0 ;;
  host-env-path) echo "$HOST_ENV_FILE"; exit 0 ;;
  firewall) IFACE="<iface>" KEEP_OLD=0; fw_rules; exit 0 ;;
  logrotate) logrotate_conf; exit 0 ;;
  acquis) acquis_conf; exit 0 ;;
esac

DEPLOY_PUBKEY="${DEPLOY_PUBKEY:-$DEFAULT_PUBKEY}"
[ "$(id -u)" -eq 0 ] || { echo "run as root" >&2; exit 1; }
[ -n "$DEPLOY_PUBKEY" ] || { echo "DEPLOY_PUBKEY is required for --env ${ENV_NAME}" >&2; exit 1; }
command -v docker >/dev/null || { echo "docker is expected on this host" >&2; exit 1; }
# OpenBao 2.x does not lock its memory, so with swap on its secrets could be
# paged to disk. On this shared host the owner keeps swap on and accepts that
# risk (D-109, 2026-12-28: reading swap needs root, which already exposes the
# secrets); revisit on a dedicated production host. Warn, don't refuse.
if [ -n "$(swapon --noheadings 2>/dev/null || true)" ]; then
  echo "WARNING: swap is on; OpenBao memory may be paged to disk (accepted risk, D-109)" >&2
fi
docker network inspect traefik_public >/dev/null || { echo "network traefik_public missing" >&2; exit 1; }
export DEBIAN_FRONTEND=noninteractive

# The stack's previously opened ports (from its host.env, else D-108's).
OLD_SIP_PORT="$LEGACY_SIP_PORT" OLD_RTP="$LEGACY_RTP"
if [ -f "$PREV_HOST_ENV" ]; then
  OLD_SIP_PORT="$(sed -n 's/^SIP_PORT=//p' "$PREV_HOST_ENV")"
  OLD_RTP="$(sed -n 's/^RTP_START=//p' "$PREV_HOST_ENV"):$(sed -n 's/^RTP_END=//p' "$PREV_HOST_ENV")"
fi

echo "== packages"
apt-get update -q
apt-get install -yq ca-certificates curl gnupg logrotate openssl unattended-upgrades
dpkg-reconfigure -f noninteractive unattended-upgrades

echo "== ${DEPLOY_USER} user (forced command ${GATE})"
# The command strings CI sends are unchanged since D-108; the gate adds the
# environment, so one stack's key can never deploy the other.
install -m 0755 /dev/stdin "$GATE" <<GATE_EOF
#!/usr/bin/env bash
set -euo pipefail
cmd="\${SSH_ORIGINAL_COMMAND:-}"
case "\$cmd" in
  "tar -C ${APP_DIR} -xzf -")
    exec tar -C ${APP_DIR} --no-same-owner --exclude=./host.env --exclude=host.env \\
      --exclude=./secrets --exclude=secrets --exclude=./engine-conf --exclude=engine-conf \\
      --exclude=./openbao/issuer.token --exclude=openbao/issuer.token -xzf - ;;
  "docker login ghcr.io -u "*" --password-stdin")
    user="\${cmd#docker login ghcr.io -u }"; user="\${user% --password-stdin}"
    [[ "\$user" =~ ^[A-Za-z0-9-]{1,39}\$ ]] || { echo "refused" >&2; exit 1; }
    exec docker login ghcr.io -u "\$user" --password-stdin ;;
  "bash ${APP_DIR}/deploy.sh "*)
    tag="\${cmd#bash ${APP_DIR}/deploy.sh }"
    [[ "\$tag" =~ ^[0-9a-f]{40}\$ ]] || { echo "refused" >&2; exit 1; }
    exec bash ${APP_DIR}/deploy.sh --env ${ENV_NAME} "\$tag" ;;
  *)
    echo "refused" >&2; exit 1 ;;
esac
GATE_EOF
id "$DEPLOY_USER" >/dev/null 2>&1 || useradd -m -s /bin/bash "$DEPLOY_USER"
usermod -aG docker "$DEPLOY_USER"
install -d -m 0700 -o "$DEPLOY_USER" -g "$DEPLOY_USER" "/home/${DEPLOY_USER}/.ssh"
echo "command=\"${GATE}\",restrict ${DEPLOY_PUBKEY}" > "/home/${DEPLOY_USER}/.ssh/authorized_keys"
chown "$DEPLOY_USER:$DEPLOY_USER" "/home/${DEPLOY_USER}/.ssh/authorized_keys"
chmod 0600 "/home/${DEPLOY_USER}/.ssh/authorized_keys"
install -d -m 0750 -o "$DEPLOY_USER" -g "$DEPLOY_USER" "$APP_DIR"

echo "== firewall: ${ENV_NAME} SIP ${SIP_PORT}, RTP ${RTP_START}-${RTP_END} (chain ${CHAIN})"
NEW_RTP="${RTP_START}:${RTP_END}"
for ip in ${SIP_ALLOW//,/ }; do
  if [ -n "$OLD_SIP_PORT" ] && [ "$OLD_SIP_PORT:$OLD_RTP" != "$SIP_PORT:$NEW_RTP" ]; then
    ufw delete allow from "$ip" to any port "$OLD_SIP_PORT" proto udp >/dev/null 2>&1 || true
    ufw delete allow from "$ip" to any port "$OLD_SIP_PORT" proto tcp >/dev/null 2>&1 || true
    ufw delete allow from "$ip" to any port "$OLD_RTP" proto udp >/dev/null 2>&1 || true
  fi
  ufw allow from "$ip" to any port "$SIP_PORT" proto udp
  ufw allow from "$ip" to any port "$SIP_PORT" proto tcp
  ufw allow from "$ip" to any port "$NEW_RTP" proto udp
done
IFACE="$(ip route show default | awk '{print $5; exit}')"
# While the running stack still publishes its previous ports (the bootstrap
# runs before the deploy that moves them), keep filtering those too; the
# re-run after that deploy drops them.
KEEP_OLD=0
if [ -n "$OLD_SIP_PORT" ] && [ "$OLD_SIP_PORT:$OLD_RTP" != "$SIP_PORT:$NEW_RTP" ] \
  && grep -q ":${OLD_SIP_PORT}->" \
    <<<"$(docker ps --filter "label=com.docker.compose.project=${PROJECT}" --format '{{.Ports}}')"; then
  KEEP_OLD=1
  echo "!! ${PROJECT} still publishes ${OLD_SIP_PORT}: keeping its old rules; re-run after the next deploy"
fi
# Production takes the standard ports: refuse while another stack's chain
# still filters them (staging before its move to the offset ports).
OTHER_JUMPS="$(iptables -S DOCKER-USER | grep -E -- "-j ATSAPBX-[A-Z-]+\$" | grep -v -- "-j ${CHAIN}\$" || true)"
if grep -Eq -- "--dport (${SIP_PORT}|${NEW_RTP})( |\$)" <<<"$OTHER_JUMPS"; then
  echo "another AtsaPBX chain still filters ${SIP_PORT} or ${NEW_RTP}: deploy that stack and re-run its bootstrap first" >&2
  exit 1
fi
# A dedicated chain per stack jumped to from DOCKER-USER, so other services'
# (and the other stack's) traffic is untouched.
RULES="$(fw_rules)"
AFTER=/etc/ufw/after.rules
MARK="atsapbx"; [ "$ENV_NAME" = production ] && MARK="atsapbx-prod"
sed -i "/# BEGIN ${MARK}\$/,/# END ${MARK}\$/d" "$AFTER"
{ echo "# BEGIN ${MARK}"; echo "$RULES"; echo "# END ${MARK}"; } >> "$AFTER"
# Apply now without reloading Docker's rules: drop every jump to this
# stack's chain (whatever ports it had), then restore.
iptables -S DOCKER-USER | grep -E -- "-j ${CHAIN}\$" | sed 's/^-A /-D /' | while read -r rule; do
  # shellcheck disable=SC2086 # the rule is a list of iptables arguments
  iptables $rule
done
echo "$RULES" | iptables-restore --noflush
ufw reload >/dev/null

echo "== ${HOST_ENV_FILE}"
ENGINE_CONF_GID="$(id -g "$DEPLOY_USER")"
install -d -m 0755 -o root -g root /etc/atsapbx "$HOST_ENV_DIR"
chown root:root /etc/atsapbx "$HOST_ENV_DIR"
chmod 0755 /etc/atsapbx "$HOST_ENV_DIR"
host_env > "${HOST_ENV_FILE}.new"
chown root:root "${HOST_ENV_FILE}.new"
chmod 0644 "${HOST_ENV_FILE}.new"
mv "${HOST_ENV_FILE}.new" "$HOST_ENV_FILE"
# The copy an earlier bootstrap left in the deploy-owned stack directory.
rm -f "$LEGACY_HOST_ENV" "${LEGACY_HOST_ENV}.new"

echo "== ${ASTERISK_LOG_DIR} (Asterisk logs), ${LOGROTATE_FILE}"
# The container (uid asterisk) writes through group_add ENGINE_CONF_GID;
# setgid keeps new files in that group. Root (CrowdSec, logrotate) reads.
install -d -m 0755 "$(dirname "$(dirname "$ASTERISK_LOG_DIR")")" "$(dirname "$ASTERISK_LOG_DIR")"
install -d -m 2770 -o root -g "$DEPLOY_USER" "$ASTERISK_LOG_DIR"
chown root:"$DEPLOY_USER" "$ASTERISK_LOG_DIR"
chmod 2770 "$ASTERISK_LOG_DIR"
logrotate_conf > "$LOGROTATE_FILE"
chmod 0644 "$LOGROTATE_FILE"
logrotate --debug "$LOGROTATE_FILE" >/dev/null 2>&1 || { echo "logrotate rejects ${LOGROTATE_FILE}" >&2; exit 1; }

if [ "$OPENBAO" = off ]; then
  echo "== OpenBao: off for ${ENV_NAME} (D-110): no host side, no timers"
  for t in bao-issuer-renew bao-app-secret-id; do
    systemctl disable --now "atsapbx-${ENV_NAME}-${t}.timer" 2>/dev/null || true
  done
else
# --- OpenBao on: everything up to the matching `fi` below (not indented:
# it holds heredocs).
echo "== OpenBao host side: ${OPENBAO_DIR}, ${OPENBAO_AUDIT_DIR}"
install -d -m 0755 -o root -g root "$OPENBAO_DIR"
chown root:root "$OPENBAO_DIR"; chmod 0755 "$OPENBAO_DIR"
if [ "$(openbao_tls "$OPENBAO_CA_DIR" "$OPENBAO_TLS_DIR")" = renewed ]; then
  echo "issued the openbao.internal server certificate (1 year)"
  # A running server reloads its listener certificate on SIGHUP.
  docker ps -q --filter "label=com.docker.compose.project=${PROJECT}" --filter label=com.docker.compose.service=openbao \
    | xargs -r docker kill --signal=HUP >/dev/null
fi
if [ -n "$OPENBAO_UNSEAL_DIR" ]; then
  install -d -m 0700 -o root -g root "$OPENBAO_UNSEAL_DIR"
  chown root:root "$OPENBAO_UNSEAL_DIR"; chmod 0700 "$OPENBAO_UNSEAL_DIR"
fi
install -d -m 0755 /var/lib/atsapbx "$(dirname "$OPENBAO_AUDIT_DIR")"
install -d -m 0700 -o "$OPENBAO_UID" -g "$OPENBAO_UID" "$OPENBAO_AUDIT_DIR"
chown "$OPENBAO_UID:$OPENBAO_UID" "$OPENBAO_AUDIT_DIR"; chmod 0700 "$OPENBAO_AUDIT_DIR"
openbao_logrotate_conf > "$OPENBAO_LOGROTATE_FILE"
chmod 0644 "$OPENBAO_LOGROTATE_FILE"
logrotate --debug "$OPENBAO_LOGROTATE_FILE" >/dev/null 2>&1 || { echo "logrotate rejects ${OPENBAO_LOGROTATE_FILE}" >&2; exit 1; }
# The issuer token (bao-configure.sh writes it into the stack directory) is
# periodic (72 h): renewed every 12 hours here, so it outlives a sealed day.
install -m 0755 /dev/stdin /usr/local/bin/atsapbx-bao-issuer-renew <<'RENEW_EOF'
#!/usr/bin/env bash
# Renews one stack's OpenBao issuer token (prod-readiness 2.3), from a
# systemd timer bootstrap.sh installs. Never prints the token: the renew
# answer carries it, so that output goes to /dev/null.
set -euo pipefail
env="${1:?usage: atsapbx-bao-issuer-renew staging|production}"
hostenv="/etc/atsapbx/${env}/host.env"
get() { awk -v k="$1" 'index($0, k "=") == 1 { v = substr($0, length(k) + 2) } END { print v }' "$hostenv"; }
file="$(get STACK_DIR)/openbao/issuer.token"
[ -s "$file" ] || exit 0 # not configured yet
ctr="$(docker ps -q --filter "label=com.docker.compose.project=$(get COMPOSE_PROJECT_NAME)" \
  --filter label=com.docker.compose.service=openbao)"
[ -n "$ctr" ] || { echo "openbao is not running" >&2; exit 1; }
BAO_TOKEN="$(cat "$file")" docker exec -e BAO_TOKEN "$ctr" bao token renew >/dev/null 2>&1 \
  || { echo "issuer token renewal failed (sealed, or expired: re-run bao-configure.sh)" >&2; exit 1; }
echo "issuer token renewed"
RENEW_EOF
cat > "/etc/systemd/system/atsapbx-${ENV_NAME}-bao-issuer-renew.service" <<EOF
[Unit]
Description=Renew the AtsaPBX ${ENV_NAME} OpenBao issuer token

[Service]
Type=oneshot
ExecStart=/usr/local/bin/atsapbx-bao-issuer-renew ${ENV_NAME}
EOF
cat > "/etc/systemd/system/atsapbx-${ENV_NAME}-bao-issuer-renew.timer" <<EOF
[Unit]
Description=Renew the AtsaPBX ${ENV_NAME} OpenBao issuer token every 12 hours

[Timer]
OnCalendar=*-*-* 00/12:17:00
Persistent=true

[Install]
WantedBy=timers.target
EOF
# The stack's tmpfs run directory (task 2.4/2.5): the app Agent's secret_id,
# the deploy's one-shot Agent output and the rendered engine configuration.
# Recreated empty at every boot (tmpfiles.d), so nothing in it reaches a
# disk; after a reboot the next deploy, or the timer below, refills it.
RUN_DIR="/run/atsapbx/${ENV_NAME}"
printf '%s\n' "# Written by scripts/server/bootstrap.sh --env ${ENV_NAME} (prod-readiness 2.4)." \
  "d /run/atsapbx 0755 root root -" \
  "d ${RUN_DIR} 0750 ${DEPLOY_USER} ${DEPLOY_USER} -" \
  "d ${RUN_DIR}/engine-conf 0750 ${DEPLOY_USER} ${DEPLOY_USER} -" \
  "d ${RUN_DIR}/app-agent 0750 ${DEPLOY_USER} ${DEPLOY_USER} -" \
  > "/etc/tmpfiles.d/atsapbx-${ENV_NAME}.conf"
systemd-tmpfiles --create "/etc/tmpfiles.d/atsapbx-${ENV_NAME}.conf"
# The app Agent's secret_id lives 7 days: a fresh one every day and after
# each boot, as the deploy user, from the stack's own bao-agent.sh (bundle).
# Nothing to do before the stack is migrated (no marker) or deployed.
cat > "/etc/systemd/system/atsapbx-${ENV_NAME}-bao-app-secret-id.service" <<EOF
[Unit]
Description=Renew the AtsaPBX ${ENV_NAME} app Agent's OpenBao secret_id
After=docker.service
ConditionPathExists=/etc/atsapbx/${ENV_NAME}/openbao-migrated
ConditionPathExists=${APP_DIR}/bao-agent.sh

[Service]
Type=oneshot
User=${DEPLOY_USER}
WorkingDirectory=${APP_DIR}
ExecStart=/usr/bin/bash ${APP_DIR}/bao-agent.sh app-secret-id --env ${ENV_NAME}
EOF
cat > "/etc/systemd/system/atsapbx-${ENV_NAME}-bao-app-secret-id.timer" <<EOF
[Unit]
Description=Renew the AtsaPBX ${ENV_NAME} app Agent's OpenBao secret_id daily and after boot

[Timer]
OnBootSec=3min
OnCalendar=*-*-* 04:41:00
Persistent=true

[Install]
WantedBy=timers.target
EOF
systemctl daemon-reload
systemctl enable --now "atsapbx-${ENV_NAME}-bao-issuer-renew.timer"
systemctl enable --now "atsapbx-${ENV_NAME}-bao-app-secret-id.timer"
fi
# --- end of OpenBao on

echo "== CrowdSec"
if ! command -v cscli >/dev/null; then
  install -m 0755 -d /etc/apt/keyrings
  curl -fsSL https://packagecloud.io/crowdsec/crowdsec/gpgkey | gpg --dearmor --yes -o /etc/apt/keyrings/crowdsec.gpg
  echo "deb [signed-by=/etc/apt/keyrings/crowdsec.gpg] https://packagecloud.io/crowdsec/crowdsec/any any main" \
    > /etc/apt/sources.list.d/crowdsec.list
  apt-get update -q
  apt-get install -yq crowdsec crowdsec-firewall-bouncer-iptables
fi
cscli collections install crowdsecurity/linux crowdsecurity/sshd crowdsecurity/traefik crowdsecurity/http-cve \
  crowdsecurity/asterisk
# Traefik logs access to stdout (--accesslog=true); read that container.
printf '%s\n' 'source: docker' 'container_name:' '  - traefik' 'labels:' '  type: traefik' \
  > /etc/crowdsec/acquis.d/atsapbx-traefik.yaml
acquis_conf > "$ACQUIS_FILE"
# Cameroon web allowlist (owner, D-113): never ban a Cameroonian (CM)
# address for a web (HTTP) scenario, so the owner, testers and customers
# cannot lock themselves out of the console by mistyping. SSH brute force
# from anywhere, Cameroon included, stays banned. Host-wide, as CrowdSec is.
install -d /etc/crowdsec/postoverflows/s01-whitelist
cat > /etc/crowdsec/postoverflows/s01-whitelist/atsapbx-cameroon-web.yaml <<'ALLOW'
name: atsapbx/cameroon-web-allowlist
description: "Owner decision D-113: never ban Cameroon (CM) addresses for web (HTTP) scenarios; SSH brute force stays banned"
whitelist:
  reason: "Cameroon web allowlist (owner, D-113)"
  expression:
    - evt.Overflow.Alert.Source.Cn == "CM" && !(evt.Overflow.Alert.Scenario contains "ssh")
ALLOW
BOUNCER=/etc/crowdsec/bouncers/crowdsec-firewall-bouncer.yaml
# CrowdSec's local API defaults to 127.0.0.1:8080, which Keycloak already
# holds on this host; move it to 8095 (engine, its client and the bouncer).
LAPI_PORT=8095
sed -i "s#listen_uri: 127.0.0.1:[0-9]*#listen_uri: 127.0.0.1:${LAPI_PORT}#" /etc/crowdsec/config.yaml
sed -i "s#^url: http://127.0.0.1:[0-9]*#url: http://127.0.0.1:${LAPI_PORT}#" /etc/crowdsec/local_api_credentials.yaml
sed -i "s#^api_url: http://127.0.0.1:[0-9]*/#api_url: http://127.0.0.1:${LAPI_PORT}/#" "$BOUNCER"
sed -i '/^iptables_chains:/,/^[^ -]/{/^iptables_chains:/d;/^ *- /d}' "$BOUNCER"
printf '%s\n' 'iptables_chains:' '  - INPUT' '  - DOCKER-USER' >> "$BOUNCER"
systemctl enable --now crowdsec crowdsec-firewall-bouncer
systemctl restart crowdsec crowdsec-firewall-bouncer

echo "== done (${ENV_NAME})"
id "$DEPLOY_USER"
iptables -S "$CHAIN"
cscli collections list
cscli bouncers list
