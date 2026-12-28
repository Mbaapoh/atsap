# syntax=docker/dockerfile:1
# The OpenBao server image (prod-readiness task 2.2, design D14.9, D-109):
# only the static `bao` binary of the vetted release, pinned by digest, on
# the app image's distroless base. No shell, busybox, apk, su-exec or
# entrypoint script: the official image's busybox findings go with them.
# The one residual HIGH (go-jose v3, CVE-2026-116587) is in the binary and
# unreachable in our use (only AppRole and token auth are mounted and no
# policy grants sys/auth); CI allow-lists exactly that ID with an expiry
# (quality/trivyignore-openbao).
#
# Upgrading OpenBao: re-vet the new release (docs/TOOLSET.md), change the
# digest here and the tag in deploy/docker-compose.server.yml together. A
# new image restarts the server, which then needs unsealing (production:
# the owner's shares, in the window).

# OpenBao 2.7.4, index digest (amd64 and arm64).
FROM quay.io/openbao/openbao@sha256:6e7c059d654591ae0bc342e9d86d7f8e8c63ecc3353d1b7ea9087da302969908 AS bao
USER root
# The Raft data and audit directories, owned by distroless's nonroot
# user: a named volume copies this ownership and mode when it is first
# created (on the host the audit directory is a bind mount bootstrap.sh
# creates with the same owner).
RUN mkdir -p /out/openbao/data /out/openbao/audit \
    && chown -R 65532:65532 /out/openbao && chmod 0700 /out/openbao/data /out/openbao/audit

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=bao /usr/bin/bao /usr/bin/bao
COPY --from=bao --chown=65532:65532 /out/openbao/data /openbao/data
COPY --from=bao --chown=65532:65532 /out/openbao/audit /openbao/audit
USER 65532:65532
EXPOSE 8200
ENTRYPOINT ["/usr/bin/bao"]
CMD ["server", "-config=/openbao/config/openbao.hcl"]
