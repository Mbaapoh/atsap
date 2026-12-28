# The console, built and served by Caddy, which also terminates TLS
# (Let's Encrypt) and proxies the API and the browser phone's WebSocket
# (D-108). Build context: the repository root.
FROM node:24-bookworm-slim AS build
WORKDIR /src/console
COPY quality/coverage-floors.json /src/quality/coverage-floors.json
COPY console/package.json console/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY console/ ./
RUN npm run build

FROM caddy:2.10-alpine
COPY deploy/web/Caddyfile /etc/caddy/Caddyfile
COPY --from=build /src/console/dist /srv
