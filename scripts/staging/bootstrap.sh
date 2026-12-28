#!/usr/bin/env bash
# One-time setup of the AtsaPBX staging host (D-108). Idempotent: safe to
# re-run (for example to change the SIP allow-list). Run as root from a
# machine that can log in to the server:
#
#   ssh -i ~/.ssh/mbaapoh-hetzner-labs root@65.21.108.94 \
#     'SIP_ALLOW="154.126.166.7" bash -s' < scripts/staging/bootstrap.sh
#
# What it does:
#   - installs Docker Engine + compose plugin (Docker's apt repository),
#     ufw, unattended-upgrades and CrowdSec (security engine plus the
#     iptables firewall bouncer, on INPUT and DOCKER-USER; sshd and Caddy
#     logs parsed; attacking IPs shared with and the community blocklist
#     received from CrowdSec's central API; no console enrolment);
#   - creates the `deploy` user (docker group) that GitHub Actions logs in
#     as, with only the CI deploy key, restricted (no pty, no forwarding);
#   - SSH: keys only (password login off; root keeps its existing key);
#   - firewall: SSH, HTTP and HTTPS open; SIP (5060 udp/tcp) and RTP
#     (10000-10200/udp) only from SIP_ALLOW. Docker-published ports bypass
#     ufw, so the same rule is enforced in iptables' DOCKER-USER chain;
#   - /opt/atsapbx owned by `deploy`, where the deploy job puts the stack.
set -euo pipefail

DEPLOY_PUBKEY='ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAILZg/ce8pn8fYYRi9QDXMpvGrCob0AEfwpZtSH4B19TQ atsapbx-staging-deploy@github-actions'
SIP_ALLOW="${SIP_ALLOW:-}"
APP_DIR=/opt/atsapbx

[ "$(id -u)" -eq 0 ] || { echo "run as root" >&2; exit 1; }
export DEBIAN_FRONTEND=noninteractive
. /etc/os-release

echo "== packages"
apt-get update -q
apt-get install -yq ca-certificates curl gnupg ufw unattended-upgrades
if ! command -v docker >/dev/null; then
  install -m 0755 -d /etc/apt/keyrings
  curl -fsSL "https://download.docker.com/linux/${ID}/gpg" -o /etc/apt/keyrings/docker.asc
  chmod a+r /etc/apt/keyrings/docker.asc
  echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/${ID} ${VERSION_CODENAME} stable" \
    > /etc/apt/sources.list.d/docker.list
  apt-get update -q
  apt-get install -yq docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
fi
systemctl enable --now docker
dpkg-reconfigure -f noninteractive unattended-upgrades

echo "== deploy user"
id deploy >/dev/null 2>&1 || useradd -m -s /bin/bash deploy
usermod -aG docker deploy
install -d -m 0700 -o deploy -g deploy /home/deploy/.ssh
echo "restrict ${DEPLOY_PUBKEY}" > /home/deploy/.ssh/authorized_keys
chown deploy:deploy /home/deploy/.ssh/authorized_keys
chmod 0600 /home/deploy/.ssh/authorized_keys
install -d -m 0750 -o deploy -g deploy "$APP_DIR"

echo "== sshd: keys only"
cat > /etc/ssh/sshd_config.d/10-atsapbx.conf <<'EOF'
PasswordAuthentication no
KbdInteractiveAuthentication no
PermitRootLogin prohibit-password
EOF
sshd -t
systemctl reload ssh 2>/dev/null || systemctl reload sshd

echo "== CrowdSec (replaces fail2ban)"
if dpkg -s fail2ban >/dev/null 2>&1; then
  systemctl disable --now fail2ban || true
  apt-get purge -yq fail2ban
fi
if ! command -v cscli >/dev/null; then
  # CrowdSec's official apt repository (packagecloud), signed.
  curl -fsSL https://packagecloud.io/crowdsec/crowdsec/gpgkey | gpg --dearmor --yes -o /etc/apt/keyrings/crowdsec.gpg
  echo "deb [signed-by=/etc/apt/keyrings/crowdsec.gpg] https://packagecloud.io/crowdsec/crowdsec/any any main" \
    > /etc/apt/sources.list.d/crowdsec.list
  apt-get update -q
  apt-get install -yq crowdsec crowdsec-firewall-bouncer-iptables
fi
cscli collections install crowdsecurity/linux crowdsecurity/sshd crowdsecurity/caddy crowdsecurity/http-cve
# Caddy writes a JSON access log to stdout; CrowdSec reads the container.
printf '%s\n' 'source: docker' 'container_name:' '  - atsapbx-web-1' 'labels:' '  type: caddy' \
  > /etc/crowdsec/acquis.d/atsapbx-caddy.yaml
# The bouncer guards the host and the published container ports.
BOUNCER=/etc/crowdsec/bouncers/crowdsec-firewall-bouncer.yaml
sed -i '/^iptables_chains:/,/^[^ -]/{/^iptables_chains:/d;/^ *- /d}' "$BOUNCER"
printf '%s\n' 'iptables_chains:' '  - INPUT' '  - DOCKER-USER' >> "$BOUNCER"
systemctl enable --now crowdsec crowdsec-firewall-bouncer
systemctl restart crowdsec crowdsec-firewall-bouncer

echo "== firewall (host)"
ufw --force reset >/dev/null
ufw default deny incoming
ufw default allow outgoing
ufw allow 22/tcp
ufw allow 80/tcp
ufw allow 443/tcp
for ip in ${SIP_ALLOW//,/ }; do
  ufw allow from "$ip" to any port 5060 proto udp
  ufw allow from "$ip" to any port 5060 proto tcp
  ufw allow from "$ip" to any port 10000:10200 proto udp
done

echo "== firewall (Docker-published ports, DOCKER-USER chain)"
IFACE="$(ip route show default | awk '{print $5; exit}')"
RULES=$(
  echo "*filter"
  echo ":DOCKER-USER - [0:0]"
  echo "-A DOCKER-USER -i ${IFACE} -m conntrack --ctstate RELATED,ESTABLISHED -j RETURN"
  echo "-A DOCKER-USER -i ${IFACE} -p tcp -m multiport --dports 80,443 -j RETURN"
  echo "-A DOCKER-USER -i ${IFACE} -p udp --dport 443 -j RETURN"
  for ip in ${SIP_ALLOW//,/ }; do
    echo "-A DOCKER-USER -i ${IFACE} -s ${ip} -p udp --dport 5060 -j RETURN"
    echo "-A DOCKER-USER -i ${IFACE} -s ${ip} -p tcp --dport 5060 -j RETURN"
    echo "-A DOCKER-USER -i ${IFACE} -s ${ip} -p udp --dport 10000:10200 -j RETURN"
  done
  echo "-A DOCKER-USER -i ${IFACE} -j DROP"
  echo "-A DOCKER-USER -j RETURN"
  echo "COMMIT"
)
# Keep the block between markers in ufw's after.rules so ufw reloads it.
AFTER=/etc/ufw/after.rules
sed -i '/# BEGIN atsapbx DOCKER-USER/,/# END atsapbx DOCKER-USER/d' "$AFTER"
{ echo "# BEGIN atsapbx DOCKER-USER"; echo "$RULES"; echo "# END atsapbx DOCKER-USER"; } >> "$AFTER"
ufw --force enable
ufw reload
systemctl restart docker

echo "== done"
echo "deploy user: $(id deploy)"
echo "SIP/RTP allowed from: ${SIP_ALLOW:-<none: closed>}"
ufw status | head -20
cscli collections list
cscli bouncers list
