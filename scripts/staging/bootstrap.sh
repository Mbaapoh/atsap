#!/usr/bin/env bash
# One-time setup of AtsaPBX staging on the SHARED host 65.21.108.94
# (D-108). The host already runs Docker, ufw, Traefik (network
# traefik_public, resolver `le`) and other services, so this script adds
# only what AtsaPBX needs and never resets the firewall, restarts Docker,
# or changes SSH. Idempotent. Run as root:
#
#   ssh -i ~/.ssh/mbaapoh-hetzner-labs root@65.21.108.94 \
#     'SIP_ALLOW="154.126.166.7" bash -s' < scripts/staging/bootstrap.sh
#
# Adds:
#   - the `deploy` user (docker group) for GitHub Actions, whose key is
#     locked to a forced command (atsapbx-deploy-gate): unpack the stack in
#     /opt/atsapbx, log in to GHCR, run deploy.sh <sha>. Nothing else;
#   - firewall rules for AtsaPBX's own ports only: SIP 5060 (udp/tcp) and
#     RTP 10000-10200/udp accepted from SIP_ALLOW and dropped from anyone
#     else, in ufw and in DOCKER-USER (Docker-published ports bypass ufw);
#   - CrowdSec (security engine + iptables firewall bouncer on INPUT and
#     DOCKER-USER) reading sshd and Traefik's access log, so every site
#     behind Traefik is covered; attacking IPs are shared with, and the
#     community blocklist received from, CrowdSec's central API; no
#     console enrolment;
#   - unattended security upgrades.
set -euo pipefail

DEPLOY_PUBKEY='ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAILZg/ce8pn8fYYRi9QDXMpvGrCob0AEfwpZtSH4B19TQ atsapbx-staging-deploy@github-actions'
SIP_ALLOW="${SIP_ALLOW:-}"
APP_DIR=/opt/atsapbx
GATE=/usr/local/bin/atsapbx-deploy-gate

[ "$(id -u)" -eq 0 ] || { echo "run as root" >&2; exit 1; }
command -v docker >/dev/null || { echo "docker is expected on this host" >&2; exit 1; }
docker network inspect traefik_public >/dev/null || { echo "network traefik_public missing" >&2; exit 1; }
export DEBIAN_FRONTEND=noninteractive

echo "== packages"
apt-get update -q
apt-get install -yq ca-certificates curl gnupg unattended-upgrades
dpkg-reconfigure -f noninteractive unattended-upgrades

echo "== deploy user (forced command)"
install -m 0755 /dev/stdin "$GATE" <<'GATE_EOF'
#!/usr/bin/env bash
set -euo pipefail
cmd="${SSH_ORIGINAL_COMMAND:-}"
case "$cmd" in
  "tar -C /opt/atsapbx -xzf -")
    exec tar -C /opt/atsapbx --no-same-owner -xzf - ;;
  "docker login ghcr.io -u "*" --password-stdin")
    user="${cmd#docker login ghcr.io -u }"; user="${user% --password-stdin}"
    [[ "$user" =~ ^[A-Za-z0-9-]{1,39}$ ]] || { echo "refused" >&2; exit 1; }
    exec docker login ghcr.io -u "$user" --password-stdin ;;
  "bash /opt/atsapbx/deploy.sh "*)
    tag="${cmd#bash /opt/atsapbx/deploy.sh }"
    [[ "$tag" =~ ^[0-9a-f]{40}$ ]] || { echo "refused" >&2; exit 1; }
    exec bash /opt/atsapbx/deploy.sh "$tag" ;;
  *)
    echo "refused" >&2; exit 1 ;;
esac
GATE_EOF
id deploy >/dev/null 2>&1 || useradd -m -s /bin/bash deploy
usermod -aG docker deploy
install -d -m 0700 -o deploy -g deploy /home/deploy/.ssh
echo "command=\"${GATE}\",restrict ${DEPLOY_PUBKEY}" > /home/deploy/.ssh/authorized_keys
chown deploy:deploy /home/deploy/.ssh/authorized_keys
chmod 0600 /home/deploy/.ssh/authorized_keys
install -d -m 0750 -o deploy -g deploy "$APP_DIR"

echo "== firewall: AtsaPBX SIP/RTP only"
for ip in ${SIP_ALLOW//,/ }; do
  ufw allow from "$ip" to any port 5060 proto udp
  ufw allow from "$ip" to any port 5060 proto tcp
  ufw allow from "$ip" to any port 10000:10200 proto udp
done
IFACE="$(ip route show default | awk '{print $5; exit}')"
# A dedicated chain jumped to from DOCKER-USER, so other services' traffic
# is untouched: only our three port ranges are filtered.
RULES=$(
  echo "*filter"
  echo ":ATSAPBX-SIP - [0:0]"
  for ip in ${SIP_ALLOW//,/ }; do echo "-A ATSAPBX-SIP -s ${ip} -j RETURN"; done
  echo "-A ATSAPBX-SIP -j DROP"
  echo "-I DOCKER-USER -i ${IFACE} -p udp --dport 5060 -m conntrack --ctstate NEW -j ATSAPBX-SIP"
  echo "-I DOCKER-USER -i ${IFACE} -p tcp --dport 5060 -m conntrack --ctstate NEW -j ATSAPBX-SIP"
  echo "-I DOCKER-USER -i ${IFACE} -p udp --dport 10000:10200 -m conntrack --ctstate NEW -j ATSAPBX-SIP"
  echo "COMMIT"
)
AFTER=/etc/ufw/after.rules
sed -i '/# BEGIN atsapbx/,/# END atsapbx/d' "$AFTER"
{ echo "# BEGIN atsapbx"; echo "$RULES"; echo "# END atsapbx"; } >> "$AFTER"
# Apply now without reloading Docker's rules: drop old jumps, then restore.
while iptables -D DOCKER-USER -i "$IFACE" -p udp --dport 5060 -m conntrack --ctstate NEW -j ATSAPBX-SIP 2>/dev/null; do :; done
while iptables -D DOCKER-USER -i "$IFACE" -p tcp --dport 5060 -m conntrack --ctstate NEW -j ATSAPBX-SIP 2>/dev/null; do :; done
while iptables -D DOCKER-USER -i "$IFACE" -p udp --dport 10000:10200 -m conntrack --ctstate NEW -j ATSAPBX-SIP 2>/dev/null; do :; done
echo "$RULES" | iptables-restore --noflush
ufw reload >/dev/null

echo "== CrowdSec"
if ! command -v cscli >/dev/null; then
  install -m 0755 -d /etc/apt/keyrings
  curl -fsSL https://packagecloud.io/crowdsec/crowdsec/gpgkey | gpg --dearmor --yes -o /etc/apt/keyrings/crowdsec.gpg
  echo "deb [signed-by=/etc/apt/keyrings/crowdsec.gpg] https://packagecloud.io/crowdsec/crowdsec/any any main" \
    > /etc/apt/sources.list.d/crowdsec.list
  apt-get update -q
  apt-get install -yq crowdsec crowdsec-firewall-bouncer-iptables
fi
cscli collections install crowdsecurity/linux crowdsecurity/sshd crowdsecurity/traefik crowdsecurity/http-cve
# Traefik logs access to stdout (--accesslog=true); read that container.
printf '%s\n' 'source: docker' 'container_name:' '  - traefik' 'labels:' '  type: traefik' \
  > /etc/crowdsec/acquis.d/atsapbx-traefik.yaml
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

echo "== done"
id deploy
iptables -S ATSAPBX-SIP
cscli collections list
cscli bouncers list
