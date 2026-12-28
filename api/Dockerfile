# syntax=docker/dockerfile:1

FROM golang:1.26.12-bookworm AS build
WORKDIR /src

COPY go.mod go.sum ./
# The module and build caches are BuildKit cache mounts: this rig's link
# is ~0.4 MB/s, so the first build downloads for several minutes and every
# later one reuses the cache even when go.mod changes.
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY cmd ./cmd
COPY internal ./internal

# DEV_LICENCE_PUBKEY is empty for every real build, so the binary trusts
# only the vendor key. `make dev-licence` sets it for the local dev rig
# alone (pbx-call-placement design D8), and `make images-push` refuses to
# publish while it is set.
ARG DEV_LICENCE_PUBKEY=""
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux go build -trimpath \
    -ldflags="-s -w -X atsap-api/internal/licensing/domain.developmentPublicKeyHex=${DEV_LICENCE_PUBKEY}" \
    -o /out/atsap-api ./cmd/atsap-api

# Staging's OpenBao unseal sidecar (prod-readiness 2.2, OQ-12b): shipped
# here, not in the OpenBao image, so changing it never restarts (and so
# never seals) the server. Production does not run it.
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" \
    -o /out/openbao-unsealer ./cmd/openbao-unsealer

# The local recording store's mount point (pbx-voicemail design D11). A
# named volume copies the image's ownership and mode when it is first
# created, so this makes atsapbx-recordings nonroot-owned and 0700; the
# distroless runtime has no shell to mkdir or chown with.
RUN mkdir -p /out/recordings && chmod 0700 /out/recordings

FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /app
COPY --from=build /out/atsap-api /usr/local/bin/atsap-api
COPY --from=build /out/openbao-unsealer /usr/local/bin/openbao-unsealer
# postgres.MigrateUp is called with the relative path "migrations" —
# WORKDIR here must match api/'s own layout (mise run run's cwd) so the
# same relative path resolves in both contexts with no code branching.
COPY migrations ./migrations
COPY --from=build --chown=nonroot:nonroot /out/recordings /var/lib/atsapbx/recordings

USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/atsap-api"]
