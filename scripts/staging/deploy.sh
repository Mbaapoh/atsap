#!/usr/bin/env bash
# Runs on the staging host as `deploy`, from /opt/atsapbx (D-108).
# Called by .github/workflows/staging-deploy.yml after it has copied the
# compose file, the Postgres init scripts and env.example here and logged
# Docker in to GHCR. Usage: deploy.sh <image-tag>
set -euo pipefail
cd /opt/atsapbx
TAG="${1:?usage: deploy.sh <image-tag>}"
SITE=atsap.uat.mbaapoh.com
COMPOSE=(docker compose -f docker-compose.staging.yml --env-file .env)

# First deploy only: a staging .env from the example, with a random JWT
# signing key. Internal passwords stay the dev values baked into the
# images (no service other than Caddy and SIP/RTP is published); the
# production configuration replaces them (core/conf.prod).
if [ ! -f .env ]; then
  umask 077
  cp env.example .env
  sed -i "s/^ATSAPBX_JWT_KEY=.*/ATSAPBX_JWT_KEY=$(openssl rand -hex 32)/" .env
  sed -i '/^NATS_URL=/d;/^ARI_URL=/d;/^AMI_ADDR=/d' .env
  echo "SITE_ADDRESS=${SITE}" >> .env
  echo "first deploy: created .env"
fi

export IMAGE_TAG="$TAG"
"${COMPOSE[@]}" pull --quiet
"${COMPOSE[@]}" up -d --remove-orphans --wait --wait-timeout 300

echo "== smoke"
for _ in $(seq 1 30); do
  if curl -fsS -o /dev/null "https://${SITE}/readyz"; then break; fi
  sleep 5
done
curl -fsS "https://${SITE}/readyz" >/dev/null
curl -fsS -o /dev/null "https://${SITE}/"
"${COMPOSE[@]}" exec -T postgres psql -U "$(grep ^POSTGRES_USER= .env | cut -d= -f2)" \
  -d atsapbx -tAc "select 'schema '||version||case when dirty then ' DIRTY' else '' end from schema_migrations"
"${COMPOSE[@]}" ps --format '{{.Service}} {{.Status}}'

# Remove only this stack's older images (the host is shared).
docker images --format '{{.Repository}}:{{.Tag}}' 'ghcr.io/mbaapoh/atsap-*' \
  | grep -v -e ":${TAG}$" -e ':staging$' -e ':buildcache$' | xargs -r docker rmi >/dev/null 2>&1 || true
echo "deployed ${TAG}"
