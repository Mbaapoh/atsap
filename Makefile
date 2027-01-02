# AtsaPBX — single entrypoint for local workflows.
#
# Invoke via mise so recipes resolve the PINNED toolchain (.mise.toml):
#   mise run <task>          # thin wrappers, same names as the targets below
#   mise exec -- make <target>
# Bare `make` works only if go/tilt/docker/buf/golangci-lint are already on
# PATH at the right versions — supported path is mise (README, D-60).
#
# Split of responsibilities (D-60):
#   deploy/docker-compose.yml owns TOPOLOGY (services, networks, ports),
#   Tiltfile owns ORCHESTRATION (build strategy, startup order, reload),
#   this file owns WORKFLOWS (the commands humans and CI type).

MAKEFLAGS += --no-print-directory
SHELL := /bin/bash
.SHELLFLAGS := -eu -o pipefail -c

REGISTRY ?= registry.example.com/atsap
IMAGE_TAG ?= latest
# --env-file: compose interpolates ${...} from the PROJECT directory
# (deploy/), not the repo root, so the root .env is passed explicitly — it
# carries ATSAPBX_DEV_LICENCE_PUBKEY into the app's build args.
COMPOSE := docker compose $(if $(wildcard .env),--env-file .env) -f deploy/docker-compose.yml
COMPOSE_PROD := docker compose -f deploy/docker-compose.prod.yml

.DEFAULT_GOAL := help

##@ General

.PHONY: help
help: ## Display this help
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z0-9_.-]+:.*?##/ { printf "  \033[36m%-14s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Local stack (compose)

.PHONY: env dev dev-licence dev-down dev-app dev-logs dev-user rig-restore
env: ## Create .env from .env.example if missing
	test -f .env || cp .env.example .env

# not-under-tilt refuses a compose rebuild while Tilt runs: it would
# replace Tilt's live-updating container with the production image behind
# Tilt's back. With Tilt up, just save the file.
not-under-tilt:
	@if tilt get session >/dev/null 2>&1; then \
		echo "Tilt is running: save the file and Tilt live-updates it (UI http://localhost:10350)."; \
		echo "Run 'make tilt-down' first if you really want a compose rebuild."; \
		exit 1; \
	fi

dev: env not-under-tilt ## Start dev stack (Asterisk + Postgres + NATS + app)
	$(COMPOSE) up --build

# The dev app boots in Setup — no call path — because a real build trusts
# only the vendor key (D-52, D-54). This creates a throwaway keypair under
# the gitignored .dev-licence/, writes its public key and a token it
# signed into .env, and rebuilds the app to trust that key. Nothing is
# committed, and images-push builds with the key explicitly empty
# (pbx-call-placement design D8).
dev-licence: env ## Licence the local dev app with a throwaway dev key
	mkdir -p .dev-licence
	cd api && go run ./cmd/dev-licence -dir ../.dev-licence > ../.dev-licence/env.lines.tmp
	grep -v '^ATSAPBX_DEV_LICENCE_PUBKEY=\|^ATSAPBX_LICENSE_TOKEN=' .env > .dev-licence/env.tmp || true
	cat .dev-licence/env.lines.tmp >> .dev-licence/env.tmp
	mv .dev-licence/env.tmp .env && rm -f .dev-licence/env.lines.tmp
	docker compose --env-file .env -f deploy/docker-compose.yml up -d --build app

dev-down: ## Stop and remove the dev stack
	$(COMPOSE) down

dev-user: ## Create or reset a console login (dev@example.test, two Tenants) on the dev rig
	./scripts/dev-user.sh

dev-app: not-under-tilt ## Rebuild + restart only the app service (when Tilt is NOT running)
	$(COMPOSE) up -d --build app

dev-logs: ## Tail the dev stack's logs
	$(COMPOSE) logs -f

# Restore the dev rig between test tiers. Two independent things rot, and
# neither symptom names its cause:
#
#   1. The integration tier's cleanup drops the schema (each suite
#      migrates down on exit), leaving e2e facing a database with no
#      tables and sip-ua deregistered — since ps_contacts became
#      realtime-backed, registrations live in Postgres (D-47).
#
#   2. (FIXED in Asterisk 22.11.0 — kept as history, and as the reason
#      the engine version is pinned.) Asterisk's ARI WebSocket used to
#      stop accepting event streams after serving a handful of them: the
#      HTTP API still answered 200, but every stream dial timed out and
#      the app logged "ari: event stream disconnected, retrying" on a
#      growing backoff. The test-side symptom was "timed out waiting for
#      Stasis app voip-app-e2e to register", which names neither Asterisk
#      nor WebSockets and sends you looking at your own test. Root cause
#      was upstream issue #2020, an inbound websocket session leak;
#      restarting Asterisk was the only workaround. If this ever
#      returns, check the engine version FIRST
#      (docs/ASTERISK-INTEGRATION.md §2.1.1) before suspecting the test.
#      The identical symptom on 22.11.0 is a different cause — an ARI
#      teardown deadlock, upstream #2170 — avoided by never requesting
#      subscribeAll (§2.1.2). Restarting Asterisk clears either.
#
# Order matters: Asterisk first (it owns the ARI listener and the
# registrations), then the app (it migrates on boot), then sip-ua (it
# must register against the schema that results).
rig-restore: ## Restore the dev rig between test tiers
	docker restart deploy-asterisk-1 >/dev/null
	sleep 18
	docker restart deploy-app-1 >/dev/null
	sleep 8
	docker restart deploy-sipua-1 >/dev/null
	sleep 12
	docker exec deploy-asterisk-1 asterisk -rx 'pjsip show contacts'

##@ Local stack (Tilt)

.PHONY: tilt-up tilt-down tilt-ci
tilt-up: env ## Start stack under Tilt (live reload for Go services; UI :10350)
	tilt up

tilt-down: ## Stop the Tilt-managed stack
	tilt down

tilt-ci: env ## Headless Tilt bring-up; exits 0 once all workloads are healthy
	tilt ci

##@ Go

.PHONY: build run test lint vuln proto tidy
build: ## Build the Go binary to ./bin/atsap-api
	cd api && CGO_ENABLED=0 go build -o ../bin/atsap-api ./cmd/atsap-api

run: ## Run the Go app locally (expects Asterisk reachable, see .env)
	cd api && go run ./cmd/atsap-api

test: ## Run the Go test suite (race + cover, in api/)
	cd api && go test ./... -race -cover

# --build-tags is not optional. Without it golangci-lint never compiles a
# file behind //go:build integration or //go:build e2e, so depguard's
# boundary rules — the architectural gate — silently skipped every
# integration and e2e test in the repo. That went unnoticed because the
# untagged run reports "0 issues", which reads like coverage rather than
# absence. Adding the tags surfaced nine real findings on 2026-09-08.
lint: ## Run golangci-lint (including tagged integration and e2e files)
	cd api && golangci-lint run --build-tags integration,e2e ./...

vuln: ## Run govulncheck (pinned, matches CI GOVULNCHECK_VERSION)
	cd api && go run golang.org/x/vuln/cmd/govulncheck@v1.7.0 ./...

# buf.yaml has configured lint and breaking rules since LLD-01, but
# nothing ever ran them — the proto contract was unguarded while
# docs/API.md claimed otherwise. A reshape of an RPC that already has a
# consumer now fails here rather than in a partner's client.
#
# Compared against origin/develop, the integration branch, rather than
# main: main still predates the protos entirely (it has no .proto files
# at all), so it cannot serve as a baseline yet. Move this to main once
# develop is promoted and main carries the contract.
proto: ## Lint protos + breaking-change check against the integration branch
	cd api && buf lint && buf breaking --against '../.git#branch=origin/develop,subdir=api'

tidy: ## Tidy go modules
	cd api && go mod tidy

##@ Console (console/, D-68; Node and npm pinned by console/mise.toml)

# Node and npm are pinned in console/mise.toml, which mise only reads from
# inside console/, so every recipe runs npm through `mise exec` there.
.PHONY: console-install console-gen console-test console-lint console-build console-e2e console-integration console-soak console-uat console-check console-audit
console-install: ## Install the console's locked dependencies (npm ci)
	cd console && mise exec -- npm ci

console-gen: ## Regenerate the console's TypeScript API clients from api/proto
	cd console && mise exec -- npm run gen

console-test: ## Typecheck and run the console's component tests with coverage (floors: quality/coverage-floors.json)
	cd console && mise exec -- npm run typecheck && mise exec -- npm run coverage

console-lint: ## Lint the console: Oxlint, type-aware, every finding fails (.oxlintrc.json; D-68 amendment)
	cd console && mise exec -- npm run lint

console-build: ## Build the console for production into console/dist
	cd console && mise exec -- npm run build

console-e2e: ## Console browser E2E with the API mocked (Chromium)
	cd console && mise exec -- npm run e2e

console-integration: ## Console against the real API on the Tilt rig (fails if the rig is down)
	cd console && mise exec -- npm run integration

console-soak: ## Console integration tier RUNS times (default 3) on the rig; fails on any fixture residue or engine divergence
	scripts/console-soak.sh

console-uat: ## Console UAT: the HLD-18 user journeys end to end on the Tilt rig
	cd console && mise exec -- npm run uat

console-check: console-lint console-test console-e2e console-integration console-uat console-audit secrets ## Every console tier, in order, plus lint and the secret scan

console-audit: ## Audit the console's production dependencies (high and above)
	cd console && mise exec -- npm run audit:prod

##@ Gates and docs

.PHONY: docs diagrams ci check-collab install-hooks ops-check
docs: ## Doc wiring checks (HLD markers, decision refs, internal links)
	./scripts/check-docs.sh

check-collab: ## Multi-agent branch, WORKBOARD.md claim and task-lock checks (COLLABORATION.md)
	./scripts/check-collab.sh

ops-check: ## K tier for the server stack: shellcheck, compose per env, render and .env fixtures, deploy step order and host.env, security log to CrowdSec, audit.sh decisions, DB role stage, secret rotation, OpenBao policies and server (+ engine load if CORE_IMAGE is set)
	@if command -v shellcheck >/dev/null; then shellcheck -x scripts/server/*.sh scripts/server/checks/*.sh scripts/server/test/*.sh; \
	else docker run --rm -v "$(CURDIR):/mnt" -w /mnt koalaman/shellcheck:stable -x scripts/server/*.sh scripts/server/checks/*.sh scripts/server/test/*.sh; fi
	bash scripts/server/test/compose_test.sh
	bash scripts/server/test/render_test.sh
	bash scripts/server/test/app_env_test.sh
	bash scripts/server/test/deploy_test.sh
	bash scripts/server/test/audit_test.sh
	bash scripts/server/test/security_log_test.sh
	bash scripts/server/test/crowdsec_signup_test.sh
	@if docker info >/dev/null 2>&1; then bash scripts/server/test/db_roles_test.sh && bash scripts/server/test/rotate_test.sh \
		&& bash scripts/server/test/bao_policy_test.sh && bash scripts/server/test/bao_server_test.sh \
		&& bash scripts/server/test/bao_agent_test.sh; \
	else echo "db_roles_test, rotate_test, bao_policy_test, bao_server_test and bao_agent_test skipped: Docker is not available"; fi
	@if [ -n "$${CORE_IMAGE:-}" ]; then bash scripts/server/test/engine_load_test.sh; \
	else echo "engine_load_test skipped: set CORE_IMAGE (e.g. atsap-core:dev or atsap-core:local)"; fi

install-hooks: ## Turn on the tracked hooks in .githooks/ (COLLABORATION.md)
	./scripts/install-hooks.sh

# Not in `ci`: unlike check-docs.sh this needs mermaid-cli and a Chromium
# binary, which the CI image does not carry yet. Run it whenever a
# diagram changes; wiring it into Jenkins means adding chromium there.
diagrams: ## Render every mermaid diagram in docs/ (needs Chromium; not in ci)
	./scripts/check-diagrams.sh

ci: docs check-collab lint vuln test ## Full local gate in pipeline order

##@ Quality and supply chain (D-71)

# Every tool here is pinned in .mise.toml and run through it, so the gate
# is the same on a laptop and in Jenkins. Reports land in coverage/ and
# quality-reports/ (both gitignored); Jenkins archives and publishes them.
TOOL := mise exec --
# D-35, as clarified by D-71: OSI/FSF permissive licences only. Named,
# reasoned exceptions live in quality/osv-scanner.toml.
LICENCE_ALLOWLIST := Apache-2.0,MIT,BSD-2-Clause,BSD-3-Clause,ISC,PostgreSQL,MIT-0,BlueOak-1.0.0,CC0-1.0
# Trivy's database: GHCR first, Google's mirror as the fallback.
export TRIVY_DB_REPOSITORY ?= ghcr.io/aquasecurity/trivy-db:2,mirror.gcr.io/aquasec/trivy-db:2
# The mirror's Java DB path can 404; GHCR is the source of truth. The
# cached DB is used when an update is unavailable (image-scan is offline-
# tolerant; CI warms it in the quality job).
export TRIVY_JAVA_DB_REPOSITORY ?= ghcr.io/aquasecurity/trivy-java-db:1
REPORTS := quality-reports

.PHONY: coverage coverage-all coverage-ratchet sca secrets secrets-history sbom image-scan quality
coverage: ## Go unit coverage, merged and gated against the "unit" floors
	TIERS="unit" $(TOOL) ./scripts/coverage-go.sh

coverage-all: ## Go coverage across unit, integration and e2e (Tilt rig), gated against the "all" floors
	TIERS="unit integration e2e" $(TOOL) ./scripts/coverage-go.sh

coverage-ratchet: ## Raise every coverage floor to what was just measured (never lowers); commit the result
	cd api && $(TOOL) go run ./cmd/covergate -profile ../coverage/go/merged.out -floors ../quality/coverage-floors.json -section "$${SECTION:-unit}" -ratchet
	cd console && $(TOOL) npm run coverage:ratchet

sca: ## Dependency vulnerabilities and licences (OSV-Scanner, D-35 allowlist) plus govulncheck
	mkdir -p $(REPORTS)
	$(TOOL) osv-scanner scan source --config quality/osv-scanner.toml \
		-L api/go.mod -L console/package-lock.json --licenses="$(LICENCE_ALLOWLIST)" \
		--format sarif --output-file $(REPORTS)/osv.sarif || \
		{ $(TOOL) osv-scanner scan source --config quality/osv-scanner.toml \
			-L api/go.mod -L console/package-lock.json --licenses="$(LICENCE_ALLOWLIST)"; exit 1; }
	cd api && $(TOOL) go run golang.org/x/vuln/cmd/govulncheck@v1.7.0 ./...

secrets: ## Committed-secret scan of the working tree (gitleaks)
	mkdir -p $(REPORTS)
	$(TOOL) gitleaks dir --no-banner --redact -c quality/gitleaks.toml --max-target-megabytes 5 \
		--report-format sarif --report-path $(REPORTS)/gitleaks.sarif .

secrets-history: ## Secret scan of the full git history (gitleaks)
	$(TOOL) gitleaks git --no-banner --redact -c quality/gitleaks.toml .

image-scan: docker-build ## Trivy: fixable HIGH/CRITICAL in the production images fail (full report retained)
	mkdir -p $(REPORTS)
	# The API image is scanned strictly: every HIGH/CRITICAL fails.
	$(TOOL) trivy image --quiet --timeout 20m --scanners vuln --skip-java-db-update \
		--severity HIGH,CRITICAL --exit-code 1 atsap-api:local
	# The Asterisk runtime is a minimal Debian base. Its remaining findings
	# are unfixed base-OS CVEs (D-86); keep the full report and fail only on
	# ones Debian has fixed.
	$(TOOL) trivy image --quiet --timeout 20m --scanners vuln --skip-java-db-update \
		--format sarif --output $(REPORTS)/trivy-core.sarif atsap-core:local >/dev/null 2>&1 || true
	$(TOOL) trivy image --quiet --timeout 20m --scanners vuln --skip-java-db-update --ignore-unfixed \
		--severity HIGH,CRITICAL --exit-code 1 atsap-core:local
	# OpenBao (task 2.2, D-109): strict like the API image, with exactly one
	# dated allow-list entry (the accepted, unreachable go-jose v3 finding).
	$(TOOL) trivy image --quiet --timeout 20m --scanners vuln --skip-java-db-update \
		--ignorefile quality/trivyignore-openbao --severity HIGH,CRITICAL --exit-code 1 atsap-openbao:local

sbom: docker-build ## CycloneDX SBOM per production image
	mkdir -p $(REPORTS)
	$(TOOL) trivy image --quiet --timeout 20m --format cyclonedx --output $(REPORTS)/sbom-atsap-api.cdx.json atsap-api:local
	$(TOOL) trivy image --quiet --timeout 20m --format cyclonedx --output $(REPORTS)/sbom-atsap-core.cdx.json atsap-core:local
	$(TOOL) trivy image --quiet --timeout 20m --format cyclonedx --output $(REPORTS)/sbom-atsap-openbao.cdx.json atsap-openbao:local

quality: lint console-lint coverage console-test sca secrets console-audit ## The hermetic quality gate: lint, coverage, SCA, secrets, audit (both stacks)

##@ Images, UAT and deploy

.PHONY: docker-build images-push uat-auto uat-placement uat-inbound deploy
docker-build: ## Build production images for the app, Asterisk and OpenBao
	docker build -t atsap-api:local api && docker build -t atsap-core:local core \
		&& docker build -t atsap-openbao:local deploy/openbao

images-push: ## Build, tag and push images to REGISTRY (IMAGE_TAG; defaults above)
	set -eu; \
	docker build --build-arg DEV_LICENCE_PUBKEY= -t "$(REGISTRY)/atsap-api:$(IMAGE_TAG)" api; \
	docker build -t "$(REGISTRY)/atsap-core:$(IMAGE_TAG)" core; \
	docker push "$(REGISTRY)/atsap-api:$(IMAGE_TAG)"; \
	docker push "$(REGISTRY)/atsap-core:$(IMAGE_TAG)"

uat-auto: ## Automated UAT on real baresip phones (rig restored after)
	./scripts/uat-auto.sh

uat-placement: ## UAT: PlaceCall over a carrier trunk between real baresip phones (needs make dev-licence)
	./scripts/uat-placement.sh

uat-inbound: ## UAT: carrier→DID→phone and desk phone→trunk between real baresip phones (needs make dev-licence)
	./scripts/uat-inbound.sh

deploy: ## Deploy prod stack on this host from pre-built images (VPS; see README)
	$(COMPOSE_PROD) pull && $(COMPOSE_PROD) up -d
