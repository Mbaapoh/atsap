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
# Print what an environment gets, without root and without touching
# anything (the K-tier tests use these): its host.env, its DOCKER-USER
# rules, its logrotate snippet, its CrowdSec acquisition file:
#
#   bash scripts/server/bootstrap.sh --env staging --print-host-env
#   bash scripts/server/bootstrap.sh --env staging --print-host-env-path
#   bash scripts/server/bootstrap.sh --env staging --print-firewall
#   bash scripts/server/bootstrap.sh --env staging --print-logrotate
#   bash scripts/server/bootstrap.sh --env staging --print-acquis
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
#   - unattended security upgrades (host-wide).
set -euo pipefail

USAGE="usage: bootstrap.sh --env staging|production [--print-host-env|--print-host-env-path|--print-firewall|--print-logrotate|--print-acquis]"
ENV_NAME="" PRINT=""
while [ $# -gt 0 ]; do
  case "$1" in
    --env) ENV_NAME="${2:-}"; shift 2 ;;
    --print-host-env | --print-host-env-path | --print-firewall | --print-logrotate | --print-acquis) PRINT="${1#--print-}"; shift ;;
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

case "$PRINT" in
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
      --exclude=./secrets --exclude=secrets --exclude=./engine-conf --exclude=engine-conf -xzf - ;;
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
